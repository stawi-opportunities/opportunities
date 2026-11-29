package jobqueue

import (
	"fmt"
	"strings"
	"time"
)

// ReconcileMode selects what the worker does with a reconcile_source command.
type ReconcileMode string

const (
	// ReconcileDryRun (default) measures and records what a reconcile would
	// deactivate and changes nothing.
	ReconcileDryRun ReconcileMode = "dry_run"
	// ReconcileEnforce deactivates listings the crawl did not observe.
	ReconcileEnforce ReconcileMode = "enforce"
	// ReconcileOff supersedes every reconcile without measuring it.
	ReconcileOff ReconcileMode = "off"
)

// ParseReconcileMode accepts dry_run, enforce or off ("" is dry_run).
func ParseReconcileMode(v string) (ReconcileMode, error) {
	switch m := ReconcileMode(strings.ToLower(strings.TrimSpace(v))); m {
	case "", ReconcileDryRun:
		return ReconcileDryRun, nil
	case ReconcileEnforce, ReconcileOff:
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
}

// DefaultReconcilePolicy: dry-run, 48h grace, at most 30% or 500 listings.
func DefaultReconcilePolicy() ReconcilePolicy {
	return ReconcilePolicy{Mode: ReconcileDryRun, Grace: 48 * time.Hour, MaxFraction: 0.3, MaxRows: 500}
}

// WithReconcilePolicy sets the reconcile policy. An unset mode is dry-run and
// unset breaker limits take the defaults; Grace is used as given.
func (s *Store) WithReconcilePolicy(p ReconcilePolicy) *Store {
	if s != nil {
		s.reconcile = &p
	}
	return s
}

func (s *Store) reconcilePolicy() ReconcilePolicy {
	d := DefaultReconcilePolicy()
	if s == nil || s.reconcile == nil {
		return d
	}
	p := *s.reconcile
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
	return p
}
