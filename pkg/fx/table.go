// Package fx holds the day's exchange rates against the US dollar: the one
// table every local amount is worked out from, whether it is only shown
// ("about €10") or charged by mobile money.
//
// Rates are fetched once a day by Refresher (fired by Trustage), checked
// against a second source and stored append-only by Store. Reads go through
// a Table, which leaves out every rate too old to use: a currency without a
// usable rate has no local amount, and its payers pay in US dollars.
package fx

import (
	"math/bits"
	"strconv"
	"strings"
	"time"
)

const (
	// USD is the currency every rate is quoted against.
	USD = "USD"

	// MaxAge is how old (since it was fetched) the latest rate of a currency
	// may be and still be used: two missed daily refreshes are tolerated,
	// the third stops local amounts in that currency.
	MaxAge = 72 * time.Hour

	// HonourWindow is how long a replaced rate is still honoured for a
	// buyer whose page showed it.
	HonourWindow = 24 * time.Hour

	// rateScale is the scale of a stored rate: units of the currency per US
	// dollar, in millionths.
	rateScale = 1_000_000

	// maxMicros bounds a stored rate so amounts cannot overflow
	// (10^12 units per dollar).
	maxMicros = 1_000_000_000_000_000_000
)

// Quote is one currency's rate in one daily table.
type Quote struct {
	// Currency is the ISO 4217 code.
	Currency string `json:"currency"`
	// RateID names the daily table the rate belongs to. Pages send it back
	// with a purchase, so the amount shown is the amount charged.
	RateID string `json:"rate_id"`
	// Micros is units of the currency per US dollar, in millionths.
	Micros int64 `json:"micros"`
	// At is when we fetched the rate.
	At time.Time `json:"at"`
	// ReplacedAt is when a newer rate took over; nil for the current one.
	ReplacedAt *time.Time `json:"replaced_at,omitempty"`
}

// Units converts US cents to whole units of the currency, rounded to the
// nearest unit (half up, never below one unit). Zero means there is no
// amount to charge.
func (q Quote) Units(usdCents int64) int64 {
	n, ok := q.scaled(usdCents, 100*rateScale)
	if !ok {
		return 0
	}
	return max(1, n)
}

// Hundredths converts US cents to hundredths of the currency's unit, for
// amounts that are shown and never charged.
func (q Quote) Hundredths(usdCents int64) int64 {
	n, _ := q.scaled(usdCents, rateScale)
	return n
}

// PerDollar is the rate as people read it: "130.23".
func (q Quote) PerDollar() string {
	return strconv.FormatFloat(float64(q.Micros)/rateScale, 'f', -1, 64)
}

// scaled is usdCents × Micros / div rounded half up, in 128 bits; false when
// there is nothing to convert or the result is beyond any price.
func (q Quote) scaled(usdCents int64, div uint64) (int64, bool) {
	if usdCents <= 0 || q.Micros <= 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(usdCents), uint64(q.Micros))
	lo, carry := bits.Add64(lo, div/2, 0)
	hi += carry
	if hi >= div {
		return 0, false
	}
	n, _ := bits.Div64(hi, lo, div)
	if n > 1<<50 {
		return 0, false
	}
	return int64(n), true
}

// Table is the usable rates at one moment. The zero Table has none: every
// price is then in US dollars.
type Table struct {
	current  map[string]Quote
	replaced map[string][]Quote
}

// NewTable keeps the quotes usable at now: each currency's latest one while
// it is no older than MaxAge, and those replaced within HonourWindow.
func NewTable(quotes []Quote, now time.Time) Table {
	t := Table{current: map[string]Quote{}, replaced: map[string][]Quote{}}
	for _, q := range quotes {
		q.Currency = normalize(q.Currency)
		if q.Micros <= 0 || q.Micros > maxMicros || q.Currency == "" || q.Currency == USD || q.RateID == "" {
			continue
		}
		if q.ReplacedAt != nil {
			if now.Sub(*q.ReplacedAt) < HonourWindow {
				t.replaced[q.Currency] = append(t.replaced[q.Currency], q)
			}
			continue
		}
		if now.Sub(q.At) > MaxAge {
			continue
		}
		if cur, ok := t.current[q.Currency]; !ok || q.At.After(cur.At) {
			t.current[q.Currency] = q
		}
	}
	return t
}

// Rate is the currency's current rate; false when there is none to use.
func (t Table) Rate(currency string) (Quote, bool) {
	q, ok := t.current[normalize(currency)]
	return q, ok
}

// Shown is the rate a page showed: the current one, or one replaced within
// HonourWindow. False when rateID names neither, and whenever the currency
// has no current rate (local amounts are then stopped altogether).
func (t Table) Shown(currency, rateID string) (Quote, bool) {
	cur, ok := t.Rate(currency)
	if !ok || rateID == "" {
		return Quote{}, false
	}
	if cur.RateID == rateID {
		return cur, true
	}
	for _, q := range t.replaced[normalize(currency)] {
		if q.RateID == rateID {
			return q, true
		}
	}
	return Quote{}, false
}

// Quotes lists every usable quote, for another service to build the same
// Table from.
func (t Table) Quotes() []Quote {
	out := make([]Quote, 0, len(t.current))
	for c, q := range t.current {
		out = append(out, q)
		out = append(out, t.replaced[c]...)
	}
	return out
}

func normalize(currency string) string {
	return strings.ToUpper(strings.TrimSpace(currency))
}
