package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/stawi-opportunities/opportunities/ui"
)

// Prices by locality. The payer's country (the edge's CF-IPCountry header:
// Cloudflare sets it and the API is reachable only through the Cloudflare
// tunnel) picks the charge currency. The local prices live in
// ui/data/plans.json ("localPrices"), next to the USD prices, so the price
// shown is the price charged and changing one is an edit to that file.

// methodCard is the hosted checkout's card method key.
const methodCard = "card"

// CurrencyUSD is the catalog currency and the charge currency outside the
// listed localities.
const CurrencyUSD = "USD"

// minorPerMajor is the ledger unit: hundredths of the currency unit for
// every currency (amount_cents; KES 1,300 is 130000, UGX 37,000 is 3700000).
const minorPerMajor = 100

// ErrCurrencyNotOffered means the payer asked to pay in a currency their
// country is not offered (only the local currency and, where the provider
// takes no local card, USD by card).
var ErrCurrencyNotOffered = errors.New("billing: currency not offered for this country")

// Price is what a checkout charges and which payment methods it offers.
type Price struct {
	// AmountMinor is hundredths of the currency unit (ledger units).
	AmountMinor int64
	// Currency is the ISO 4217 code.
	Currency string
	// Methods are the hosted checkout method keys a session for the price
	// asks for; the pages name only AdvertisedMethods.
	Methods []string
}

// Amount is the decimal major-unit amount checkout sessions take
// ("1300.00", "10.00").
func (p Price) Amount() string {
	return strconv.FormatInt(p.AmountMinor/minorPerMajor, 10) + "." + fmt.Sprintf("%02d", p.AmountMinor%minorPerMajor)
}

// Locality is one country charged in its own currency.
type Locality struct {
	Country        string   `json:"country"`
	Currency       string   `json:"currency"`
	PaymentMethods []string `json:"paymentMethods"`
	// LiveMethods are the PaymentMethods checkout offers only where the
	// provider's live capability says (channels enabled and allowed on our
	// account, e.g. pawaPay mobile money in a market that needs local
	// registration). Sessions ask for them; the pages never name them, so a
	// payer is promised only what checkout always offers.
	LiveMethods []string `json:"liveMethods"`
	// USDCard offers card in USD beside the local price (the provider takes
	// no card in the local currency there).
	USDCard bool `json:"usdCard"`
	// Prices are whole currency units by product id.
	Prices map[string]int64 `json:"prices"`
}

// LocalPrices is the "localPrices" section of ui/data/plans.json.
type LocalPrices struct {
	Localities []Locality `json:"localities"`
}

// ParseLocalPrices reads the "localPrices" section of a plans.json document.
// Countries are ISO 3166-1 alpha-2 and distinct; a currency is a 3-letter
// code other than USD and belongs to one country; every locality offers at
// least one payment method that is not live-only, a card path (local card
// or usdCard), and prices are positive whole units.
func ParseLocalPrices(raw []byte) (LocalPrices, error) {
	var doc struct {
		LocalPrices *LocalPrices `json:"localPrices"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return LocalPrices{}, fmt.Errorf("local prices: %w", err)
	}
	if doc.LocalPrices == nil {
		return LocalPrices{}, nil
	}
	out := *doc.LocalPrices
	countries := map[string]bool{}
	currencies := map[string]bool{}
	for i := range out.Localities {
		l := &out.Localities[i]
		l.Country = strings.ToUpper(strings.TrimSpace(l.Country))
		l.Currency = strings.ToUpper(strings.TrimSpace(l.Currency))
		if len(l.Country) != 2 || countries[l.Country] {
			return LocalPrices{}, fmt.Errorf("local prices: bad or repeated country %q", l.Country)
		}
		if len(l.Currency) != 3 || l.Currency == CurrencyUSD || currencies[l.Currency] {
			return LocalPrices{}, fmt.Errorf("local prices: %s: bad or repeated currency %q", l.Country, l.Currency)
		}
		if len(l.PaymentMethods) == 0 {
			return LocalPrices{}, fmt.Errorf("local prices: %s: no payment methods", l.Country)
		}
		for _, m := range l.LiveMethods {
			if !slices.Contains(l.PaymentMethods, m) {
				return LocalPrices{}, fmt.Errorf("local prices: %s: live method %q is not a payment method", l.Country, m)
			}
		}
		if len(l.advertised(l.PaymentMethods)) == 0 && !l.USDCard {
			// Card in USD is what the pages name where the local method is
			// live-only (offered only where the provider's capability says).
			return LocalPrices{}, fmt.Errorf("local prices: %s: every payment method is live-only and no usdCard", l.Country)
		}
		// Every payer has a card path the pages can name: card in the local
		// currency, or card in USD instead.
		if !slices.Contains(l.advertised(l.PaymentMethods), methodCard) && !l.USDCard {
			return LocalPrices{}, fmt.Errorf("local prices: %s: no card path (local card or usdCard)", l.Country)
		}
		for id, units := range l.Prices {
			if units <= 0 {
				return LocalPrices{}, fmt.Errorf("local prices: %s: %s must be positive", l.Country, id)
			}
		}
		countries[l.Country], currencies[l.Currency] = true, true
	}
	return out, nil
}

var localPrices = func() LocalPrices {
	lp, err := ParseLocalPrices(ui.PlansJSON)
	if err != nil {
		panic(err) // the embedded file is checked by TestLocalPrices_PlansJSON
	}
	return lp
}()

// Localities returns the countries charged in their own currency.
func Localities() []Locality { return slices.Clone(localPrices.Localities) }

func localityOf(country string) (Locality, bool) {
	country = strings.ToUpper(strings.TrimSpace(country))
	for _, l := range localPrices.Localities {
		if l.Country == country {
			return l, true
		}
	}
	return Locality{}, false
}

func localityOfCurrency(currency string) (Locality, bool) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	for _, l := range localPrices.Localities {
		if l.Currency == currency {
			return l, true
		}
	}
	return Locality{}, false
}

// usdPrice is the catalog price, paid by card.
func usdPrice(plan Plan) Price {
	return Price{AmountMinor: int64(plan.USDCents), Currency: CurrencyUSD, Methods: CheckoutMethods()}
}

// price is plan's price in the locality's currency: its listed price, or
// for a job posting product the unit's price times posts × periods (the
// same count the USD price is), so one purchase of several posts or
// months is one charge.
func (l Locality) price(plan Plan) (Price, bool) {
	units, ok := l.Prices[string(plan.ID)]
	if !ok {
		p, posting := PostingProductByID(plan.ID)
		if !posting {
			return Price{}, false
		}
		unit, priced := l.Prices[string(p.UnitID())]
		if !priced {
			return Price{}, false
		}
		units = unit * int64(p.Units())
	}
	return Price{AmountMinor: units * minorPerMajor, Currency: l.Currency, Methods: slices.Clone(l.PaymentMethods)}, true
}

// advertised is methods without the locality's live-only ones.
func (l Locality) advertised(methods []string) []string {
	out := make([]string, 0, len(methods))
	for _, m := range methods {
		if !slices.Contains(l.LiveMethods, m) {
			out = append(out, m)
		}
	}
	return out
}

// AdvertisedMethods are the methods the pages may name for p: Methods
// without the locality's live-only ones (LiveMethods), which checkout
// offers only where the provider's live capability allows. The hosted
// checkout page shows what is actually offered.
//
// The locality is found by currency: each local currency belongs to one
// country and USD to none.
func (p Price) AdvertisedMethods() []string {
	if l, ok := localityOfCurrency(p.Currency); ok {
		return l.advertised(p.Methods)
	}
	return slices.Clone(p.Methods)
}

// PriceFor is what a payer in country is charged by default: the local
// price where the country and the product have one, else the USD price.
func PriceFor(plan Plan, country string) Price {
	if l, ok := localityOf(country); ok {
		if p, ok := l.price(plan); ok {
			return p
		}
	}
	return usdPrice(plan)
}

// PriceOptions lists what a payer in country may pay plan in, the default
// first: the local price, then USD by card where the locality offers it.
func PriceOptions(plan Plan, country string) []Price {
	def := PriceFor(plan, country)
	if def.Currency == CurrencyUSD {
		return []Price{def}
	}
	l, _ := localityOf(country)
	if !l.USDCard {
		return []Price{def}
	}
	return []Price{def, usdPrice(plan)}
}

// PriceIn is the price in the currency the payer chose among PriceOptions;
// an empty choice is the default. ErrCurrencyNotOffered when the country is
// not offered that currency.
func PriceIn(plan Plan, country, currency string) (Price, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	options := PriceOptions(plan, country)
	if currency == "" {
		return options[0], nil
	}
	for _, p := range options {
		if p.Currency == currency {
			return p, nil
		}
	}
	return Price{}, fmt.Errorf("%w: %s in %s", ErrCurrencyNotOffered, plan.ID, currency)
}

// PriceInCurrency is plan's price in currency whatever the payer's country
// (the billing catalog of that currency, renewals); ok is false when the
// plan has no price in it.
func PriceInCurrency(plan Plan, currency string) (Price, bool) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == CurrencyUSD {
		return usdPrice(plan), true
	}
	if l, ok := localityOfCurrency(currency); ok {
		return l.price(plan)
	}
	return Price{}, false
}

// MethodsFor lists the hosted checkout methods a payment in currency asks
// for: the locality's methods (live-only ones included) for a local
// currency, else the USD ones. For sessions, not copy (AdvertisedMethods).
func MethodsFor(currency string) []string {
	if l, ok := localityOfCurrency(currency); ok {
		return slices.Clone(l.PaymentMethods)
	}
	return CheckoutMethods()
}

// ChargeCurrencies lists every currency a checkout may charge: USD first,
// then each locality's.
func ChargeCurrencies() []string {
	out := []string{CurrencyUSD}
	for _, l := range localPrices.Localities {
		out = append(out, l.Currency)
	}
	return out
}

// FormatAmount renders ledger units as the payer reads them: thousands
// separators and no decimals for a whole amount (130000 → "1,300",
// 250 → "2.50").
func FormatAmount(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	whole := strconv.FormatInt(minor/minorPerMajor, 10)
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := b.String()
	if frac := minor % minorPerMajor; frac != 0 {
		out = fmt.Sprintf("%s.%02d", out, frac)
	}
	if neg {
		return "-" + out
	}
	return out
}

// FormatPrice renders a price for people: "US$10", "KES 1,300".
func FormatPrice(minor int64, currency string) string {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == CurrencyUSD {
		return "US$" + FormatAmount(minor)
	}
	return currency + " " + FormatAmount(minor)
}

// Payer is where a checkout's payer is (their edge country) and the
// currency they chose ("" for the country's default). Connect handlers put
// it on the context (WithPayer) for business code that opens checkouts.
type Payer struct {
	Country  string
	Currency string
}

type payerKey struct{}

// WithPayer returns ctx carrying p.
func WithPayer(ctx context.Context, p Payer) context.Context {
	return context.WithValue(ctx, payerKey{}, Payer{
		Country:  strings.ToUpper(strings.TrimSpace(p.Country)),
		Currency: strings.ToUpper(strings.TrimSpace(p.Currency)),
	})
}

// PayerFromContext is the payer WithPayer set; zero (USD default) when none.
func PayerFromContext(ctx context.Context) Payer {
	p, _ := ctx.Value(payerKey{}).(Payer)
	return p
}

// CurrencyFor is the default charge currency of a payer in country: the
// locality's currency, else USD.
func CurrencyFor(country string) string {
	if l, ok := localityOf(country); ok {
		return l.Currency
	}
	return CurrencyUSD
}

// USDCardOffered reports whether a payer in country may pay by card in USD
// instead of the local price.
func USDCardOffered(country string) bool {
	l, ok := localityOf(country)
	return ok && l.USDCard
}
