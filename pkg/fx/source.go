package fx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/outbound"
)

const (
	// FrankfurterURL is the primary source: daily reference rates published
	// by central banks and other official bodies, about 160 currencies. Its
	// terms (frankfurter.dev, read 2026-12-19) allow commercial use in paid
	// products, SaaS billing named among them, and storing the rates
	// indefinitely; no key, no quota, no attribution asked.
	FrankfurterURL = "https://api.frankfurter.dev/v2/rates?base=USD"

	// CurrencyAPIURL and CurrencyAPIFallbackURL are the check source: daily
	// market rates from several providers, public domain (CC0-1.0).
	CurrencyAPIURL         = "https://cdn.jsdelivr.net/npm/@fawazahmed0/currency-api@latest/v1/currencies/usd.min.json"
	CurrencyAPIFallbackURL = "https://latest.currency-api.pages.dev/v1/currencies/usd.min.json"

	// sourceTimeout bounds one request.
	sourceTimeout = 20 * time.Second
	// maxSourceBody is far above either document (about 12 KB).
	maxSourceBody = 4 << 20
)

// Observation is one source's rate of one currency.
type Observation struct {
	Micros int64
	AsOf   time.Time
}

// Source reads today's rates against the US dollar, by currency code. A
// currency whose rate is missing or not a positive number is left out.
type Source interface {
	Name() string
	Rates(ctx context.Context) (map[string]Observation, error)
}

// Frankfurter reads FrankfurterURL.
type Frankfurter struct {
	url    string
	client *http.Client
}

// NewFrankfurter reads the rates at url (FrankfurterURL).
func NewFrankfurter(url string) *Frankfurter {
	return &Frankfurter{url: url, client: outbound.NewClient(sourceTimeout)}
}

// Name identifies the source in stored rates.
func (*Frankfurter) Name() string { return "frankfurter.dev" }

// Rates implements Source.
func (f *Frankfurter) Rates(ctx context.Context) (map[string]Observation, error) {
	var rows []struct {
		Date  string  `json:"date"`
		Base  string  `json:"base"`
		Quote string  `json:"quote"`
		Rate  float64 `json:"rate"`
	}
	if err := getJSON(ctx, f.client, f.url, &rows); err != nil {
		return nil, fmt.Errorf("fx: frankfurter: %w", err)
	}
	out := make(map[string]Observation, len(rows))
	for _, r := range rows {
		asOf, err := time.Parse(time.DateOnly, r.Date)
		if err != nil || normalize(r.Base) != USD {
			continue
		}
		put(out, r.Quote, r.Rate, asOf)
	}
	if len(out) == 0 {
		return nil, errors.New("fx: frankfurter: no rates in the answer")
	}
	return out, nil
}

// CurrencyAPI reads CurrencyAPIURL, then its fallback.
type CurrencyAPI struct {
	urls   []string
	client *http.Client
}

// NewCurrencyAPI reads the first of urls that answers.
func NewCurrencyAPI(urls ...string) *CurrencyAPI {
	return &CurrencyAPI{urls: urls, client: outbound.NewClient(sourceTimeout)}
}

// Name identifies the source in stored rates.
func (*CurrencyAPI) Name() string { return "currency-api" }

// Rates implements Source.
func (c *CurrencyAPI) Rates(ctx context.Context) (map[string]Observation, error) {
	var errs []error
	for _, url := range c.urls {
		var body struct {
			Date string             `json:"date"`
			USD  map[string]float64 `json:"usd"`
		}
		if err := getJSON(ctx, c.client, url, &body); err != nil {
			errs = append(errs, err)
			continue
		}
		asOf, err := time.Parse(time.DateOnly, body.Date)
		if err != nil || len(body.USD) == 0 {
			errs = append(errs, errors.New("no dated rates in the answer"))
			continue
		}
		out := make(map[string]Observation, len(body.USD))
		for code, rate := range body.USD {
			put(out, code, rate, asOf)
		}
		return out, nil
	}
	return nil, fmt.Errorf("fx: currency-api: %w", errors.Join(errs...))
}

// put records a usable rate; anything else counts as missing.
func put(out map[string]Observation, code string, rate float64, asOf time.Time) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if len(code) != 3 || code == USD || math.IsNaN(rate) || rate <= 0 {
		return
	}
	micros := math.Round(rate * rateScale)
	if micros < 1 || micros > maxMicros {
		return
	}
	out[code] = Observation{Micros: int64(micros), AsOf: asOf}
}

func getJSON(ctx context.Context, client *http.Client, url string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer util.CloseAndLogOnError(ctx, resp.Body, "fx: response body")
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxSourceBody)).Decode(into); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}
