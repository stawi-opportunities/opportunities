package jobqueue

import (
	"fmt"
	"strings"
	"time"
)

// ReconcileMode selects what the worker does with a reconcile_source command.
type ReconcileMode string

const (
	// ReconcileDryRun measures and records what a reconcile would
	// deactivate and changes nothing.
	ReconcileDryRun ReconcileMode = "dry_run"
	// ReconcileEnforce (default) deactivates listings the crawl did not
	// observe, within the blast-radius breaker.
	ReconcileEnforce ReconcileMode = "enforce"
	// ReconcileOff supersedes every reconcile without measuring it.
	ReconcileOff ReconcileMode = "off"
)

// ParseReconcileMode accepts dry_run, enforce or off ("" is enforce).
func ParseReconcileMode(v string) (ReconcileMode, error) {
	switch m := ReconcileMode(strings.ToLower(strings.TrimSpace(v))); m {
	case "", ReconcileEnforce:
		return ReconcileEnforce, nil
	case ReconcileDryRun, ReconcileOff:
		return m, nil
	default:
		return "", fmt.Errorf("jobqueue: unknown reconcile mode %q (want dry_run, enforce or off)", v)
	}
}

// ReconcilePolicy bounds source reconciliation.
type ReconcilePolicy struct {
	Mode ReconcileMode
	// Grace: a listing is deactivated only when unseen since crawl start
	// minus Grace, so one missed crawl (a flaky page) never hides it.
	Grace time.Duration
	// MaxFraction and MaxRows are the blast-radius breaker: a reconcile that
	// would hide more than MaxFraction of the source's active listings, or
	// more than MaxRows of them, is parked instead of applied.
	MaxFraction float64
	MaxRows     int
	// MinRows is the breaker's floor: the fraction only parks a reconcile
	// that would hide at least this many listings, so a small source (hide
	// 1 of 2) is reconciled instead of parked forever.
	MinRows int
	// MissedPasses: a listing is deactivated only when this many
	// consecutive complete passes (this one included) did not observe it.
	MissedPasses int
}

// DefaultReconcilePolicy: enforce; a listing must be missed by 2
// consecutive complete passes and be unseen for 48h; the breaker parks a
// reconcile hiding more than 500 listings, or at least 5 and over 30%.
func DefaultReconcilePolicy() ReconcilePolicy {
	return ReconcilePolicy{Mode: ReconcileEnforce, Grace: 48 * time.Hour, MaxFraction: 0.3, MaxRows: 500, MinRows: 5, MissedPasses: 2}
}

// WithReconcilePolicy sets the reconcile policy. An unset mode is enforce and
// unset breaker limits take the defaults; Grace is used as given.
func (s *Store) WithReconcilePolicy(p ReconcilePolicy) *Store {
	if s != nil {
		s.reconcile = &p
	}
	return s
}

// WithReconcilePolicyFunc makes the store read the reconcile policy from fn
// for every command (runtime settings). It takes precedence over
// WithReconcilePolicy; unset fields take the defaults as there.
func (s *Store) WithReconcilePolicyFunc(fn func() ReconcilePolicy) *Store {
	if s != nil {
		s.reconcileFn = fn
	}
	return s
}

func (s *Store) reconcilePolicy() ReconcilePolicy {
	d := DefaultReconcilePolicy()
	if s == nil {
		return d
	}
	var p ReconcilePolicy
	switch {
	case s.reconcileFn != nil:
		p = s.reconcileFn()
	case s.reconcile != nil:
		p = *s.reconcile
	default:
		return d
	}
	if p.Mode == "" {
		p.Mode = d.Mode
	}
	if p.Grace < 0 {
		p.Grace = 0
	}
	if p.MaxFraction <= 0 {
		p.MaxFraction = d.MaxFraction
	}
	if p.MaxRows <= 0 {
		p.MaxRows = d.MaxRows
	}
	if p.MinRows <= 0 {
		p.MinRows = d.MinRows
	}
	if p.MissedPasses <= 0 {
		p.MissedPasses = d.MissedPasses
	}
	// Keep the share rule reachable (see ExpiryPolicy.withDefaults).
	if p.MinRows > p.MaxRows {
		p.MinRows = p.MaxRows
	}
	return p
}
