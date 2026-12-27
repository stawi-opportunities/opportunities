package fx

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/outbound"
)

const (
	// readTTL is how long a read of the rates is reused, and readRetry how
	// long a failed one is not repeated. Staleness is judged on every call,
	// whatever the cache holds.
	readTTL   = 5 * time.Minute
	readRetry = 30 * time.Second
	// rereadAfter is how soon an unknown rate id may make us read again.
	rereadAfter = 5 * time.Second
	// httpReadTimeout bounds a read from the service that keeps the rates;
	// it sits on the checkout path.
	httpReadTimeout = 3 * time.Second
)

// Rates gives the usable rates right now.
type Rates interface {
	Table(ctx context.Context) Table
	// TableWith is Table for a buyer whose page showed rateID: a cache that
	// does not know it yet (another replica refreshed first) is read again.
	TableWith(ctx context.Context, currency, rateID string) Table
}

// Reader is a cached Rates over any read of the quotes. When a read fails
// the last one is kept; a rate still ages out of it after MaxAge.
type Reader struct {
	read func(ctx context.Context) ([]Quote, error)
	now  func() time.Time

	mu     sync.Mutex
	quotes []Quote
	readAt time.Time
	next   time.Time
}

// NewReader reads the rates from the store.
func NewReader(s *Store) *Reader {
	return &Reader{now: time.Now, read: func(ctx context.Context) ([]Quote, error) {
		return s.Quotes(ctx, time.Now())
	}}
}

// QuotesResponse is the body of GET /billing/rates.
type QuotesResponse struct {
	Quotes []Quote `json:"quotes"`
}

// NewHTTPReader reads the rates a service publishes at url (GET
// /billing/rates); nil when url is empty.
func NewHTTPReader(url string) *Reader {
	url = strings.TrimSpace(url)
	if url == "" {
		return nil
	}
	client := outbound.NewClient(httpReadTimeout)
	return &Reader{now: time.Now, read: func(ctx context.Context) ([]Quote, error) {
		return fetchQuotes(ctx, client, url)
	}}
}

func fetchQuotes(ctx context.Context, client *http.Client, url string) ([]Quote, error) {
	var body QuotesResponse
	if err := getJSON(ctx, client, url, &body); err != nil {
		return nil, err
	}
	if body.Quotes == nil {
		return nil, errors.New("no quotes in the answer")
	}
	return body.Quotes, nil
}

// Table implements Rates. A nil Reader has no rates.
func (r *Reader) Table(ctx context.Context) Table {
	if r == nil {
		return Table{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.table(ctx)
}

// TableWith implements Rates.
func (r *Reader) TableWith(ctx context.Context, currency, rateID string) Table {
	if r == nil {
		return Table{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.table(ctx)
	if _, ok := t.Shown(currency, rateID); ok || rateID == "" || r.now().Sub(r.readAt) < rereadAfter {
		return t
	}
	r.next = time.Time{}
	return r.table(ctx)
}

func (r *Reader) table(ctx context.Context) Table {
	now := r.now()
	if !now.Before(r.next) {
		r.readAt = now
		quotes, err := r.read(ctx)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("fx: rates unread; keeping the last read")
			r.next = now.Add(readRetry)
		} else {
			r.quotes, r.next = quotes, now.Add(readTTL)
		}
	}
	return NewTable(r.quotes, now)
}

// Forget drops the cache, so the next Table reads again (after a refresh).
func (r *Reader) Forget() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next = time.Time{}
}

// Fixed is a Rates that never changes (tests, local runs).
type Fixed Table

// Table implements Rates.
func (f Fixed) Table(context.Context) Table { return Table(f) }

// TableWith implements Rates.
func (f Fixed) TableWith(context.Context, string, string) Table { return Table(f) }

// SetClock sets the clock (tests).
func (r *Reader) SetClock(now func() time.Time) { r.now = now }
