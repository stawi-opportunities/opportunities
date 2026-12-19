package fx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pitabwire/util"
)

const (
	// maxDisagreement is how far the two sources may differ. On 2026-12-19
	// every currency mobile money collects differed by under 3%, and the
	// naira, kwacha and birr, whose official rates once trailed the market,
	// by under 0.5%.
	maxDisagreement = 0.05
	// maxDailyMove is how far a rate may move from the last accepted one.
	// The largest one-day move of a mobile money currency in 2025 and 2026
	// was 5.1% (GHS). A real move beyond it is accepted the next day, when
	// both sources still show it.
	maxDailyMove = 0.10
	// maxObservationAge is how old the day a source names may be (reference
	// rates pause over weekends and holidays).
	maxObservationAge = 7 * 24 * time.Hour
)

// Reasons a rate is held.
const (
	reasonMissing   = "missing from the source"
	reasonUnchecked = "missing from the check source"
	reasonOld       = "the source's rate is too old"
	reasonDisagree  = "the two sources disagree"
	reasonJump      = "moved too far since the last accepted rate"
)

// RateStore is what a Refresher reads and writes. *Store implements it.
type RateStore interface {
	Latest(ctx context.Context) (map[string]Record, error)
	Held(ctx context.Context, since time.Time) ([]Record, error)
	Add(ctx context.Context, records []Record) error
	Prune(ctx context.Context, before time.Time) error
}

// Refresher fetches, checks and stores the day's rates. One Refresh is one
// synchronous pass; Trustage fires it daily.
type Refresher struct {
	store   RateStore
	primary Source
	check   Source
	watched []string
	now     func() time.Time
}

// NewRefresher builds a Refresher. watched lists the currencies we charge
// in: a problem with one of them is logged as an error, others as a
// warning.
func NewRefresher(store RateStore, primary, check Source, watched []string) *Refresher {
	return &Refresher{store: store, primary: primary, check: check, watched: watched, now: time.Now}
}

// WithClock sets the clock (tests).
func (r *Refresher) WithClock(now func() time.Time) *Refresher {
	r.now = now
	return r
}

// HeldRate is a rate that was not accepted.
type HeldRate struct {
	Currency string `json:"currency"`
	Reason   string `json:"reason"`
}

// Result sums up one refresh.
type Result struct {
	RateID   string     `json:"rate_id"`
	Accepted int        `json:"accepted"`
	Held     []HeldRate `json:"held,omitempty"`
}

// Refresh stores today's table. When a source cannot be read nothing is
// stored and the last good rates stay in use (until MaxAge); the error makes
// the caller retry. A currency that fails a check is held: its last good
// rate stays in use the same way.
func (r *Refresher) Refresh(ctx context.Context) (Result, error) {
	now := r.now().UTC().Truncate(time.Microsecond)
	rates, err := r.primary.Rates(ctx)
	if err != nil {
		return Result{}, err
	}
	checks, err := r.check.Rates(ctx)
	if err != nil {
		return Result{}, err
	}
	last, err := r.store.Latest(ctx)
	if err != nil {
		return Result{}, err
	}
	held, err := r.store.Held(ctx, now.Add(-history))
	if err != nil {
		return Result{}, err
	}

	res := Result{RateID: util.IDString()}
	var records []Record
	for _, currency := range r.currencies(rates) {
		obs, found := rates[currency]
		if !found {
			r.report(ctx, &res, currency, reasonMissing, 0, 0)
			continue
		}
		rec := Record{
			SetID: res.RateID, Currency: currency, Micros: obs.Micros, AsOf: obs.AsOf,
			Source: r.primary.Name(), Status: StatusAccepted, FetchedAt: now,
		}
		if c, ok := checks[currency]; ok && now.Sub(c.AsOf) <= maxObservationAge {
			rec.CheckMicros, rec.CheckSource = c.Micros, r.check.Name()
		}
		if rec.Reason = holdReason(rec, last[currency], held, now); rec.Reason != "" {
			rec.Status = StatusHeld
			r.report(ctx, &res, currency, rec.Reason, rec.Micros, last[currency].Micros)
		} else {
			res.Accepted++
		}
		records = append(records, rec)
	}
	if err := r.store.Add(ctx, records); err != nil {
		return Result{}, err
	}
	if res.Accepted == 0 {
		return res, errors.New("fx: no rate passed the checks")
	}
	if err := r.store.Prune(ctx, now.Add(-Retention)); err != nil {
		util.Log(ctx).WithError(err).Warn("fx: old rates not deleted; the next refresh tries again")
	}
	util.Log(ctx).WithField("rate_id", res.RateID).WithField("accepted", res.Accepted).
		WithField("held", len(res.Held)).Info("fx: rates refreshed")
	return res, nil
}

// currencies is what a pass looks at, in a stable order: every currency a
// country uses that the source has, and the watched ones even when it has
// none.
func (r *Refresher) currencies(rates map[string]Observation) []string {
	var out []string
	for c := range rates {
		if known()[c] {
			out = append(out, c)
		}
	}
	for _, c := range r.watched {
		if c = normalize(c); c != USD && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// holdReason is why rec may not be used, or "". last is the currency's last
// accepted rate (zero: none) and held the rates held lately, oldest first.
func holdReason(rec, last Record, held []Record, now time.Time) string {
	switch {
	case now.Sub(rec.AsOf) > maxObservationAge:
		return reasonOld
	case rec.CheckMicros == 0:
		return reasonUnchecked
	case apart(rec.Micros, rec.CheckMicros) > maxDisagreement:
		return reasonDisagree
	case last.Micros > 0 && apart(rec.Micros, last.Micros) > maxDailyMove && !confirmed(rec, last, held):
		return reasonJump
	}
	return ""
}

// confirmed reports whether an earlier day already showed a jump to about
// the same rate, with both sources agreeing then too.
func confirmed(rec, last Record, held []Record) bool {
	today := rec.FetchedAt.Truncate(24 * time.Hour)
	for _, h := range held {
		if h.Currency == rec.Currency && h.Reason == reasonJump &&
			h.FetchedAt.After(last.FetchedAt) && h.FetchedAt.Before(today) &&
			apart(rec.Micros, h.Micros) <= maxDisagreement {
			return true
		}
	}
	return false
}

// apart is the difference between two positive rates, relative to the
// smaller one.
func apart(a, b int64) float64 {
	lo, hi := float64(min(a, b)), float64(max(a, b))
	if lo <= 0 {
		return 1
	}
	return hi/lo - 1
}

func (r *Refresher) report(ctx context.Context, res *Result, currency, reason string, micros, last int64) {
	res.Held = append(res.Held, HeldRate{Currency: currency, Reason: reason})
	log := util.Log(ctx).WithField("currency", currency).WithField("reason", reason).
		WithField("rate", perDollar(micros)).WithField("last_accepted", perDollar(last))
	if slices.ContainsFunc(r.watched, func(c string) bool { return normalize(c) == currency }) {
		log.Error("fx: rate held for a currency we charge in; the last accepted rate stays in use, then mobile money stops")
		return
	}
	log.Warn("fx: rate held; the last accepted rate stays in use")
}

func perDollar(micros int64) string {
	return fmt.Sprintf("%.6f", float64(micros)/rateScale)
}
