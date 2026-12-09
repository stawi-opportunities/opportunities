// Package cvfixes is the business layer of GET /me/cv/fixes: a seeker's
// latest CV fixes, limited for the free plan on the server.
package cvfixes

import (
	"context"
	"errors"
	"fmt"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
)

// FreeVisible is how many fixes a seeker without an active plan sees in
// full; the rest are only counted.
const FreeVisible = 1

// ErrTierLookup reports that the seeker's plan could not be read. The
// caller answers with an error rather than guessing free or paid.
var ErrTierLookup = errors.New("cvfixes: plan lookup failed")

// Store reads a candidate's latest fixes (candidatestore.CVFixesRepository).
type Store interface {
	Latest(ctx context.Context, candidateID string) (*candidatestore.CVFixesRecord, error)
}

// TierResolver says whether the subject has an active plan. A nil
// *freetier.Gate satisfies it and fails closed (not paid).
type TierResolver interface {
	Paid(ctx context.Context, subject string) (bool, error)
}

// Service assembles the fixes view.
type Service struct {
	Store Store
	Tier  TierResolver
}

// View is what one seeker may see.
type View struct {
	// Present is false when no fixes were worked out for the seeker's CV
	// (no CV, or it is still being read).
	Present   bool
	Paid      bool
	CVVersion int
	// Total counts every fix, shown or locked.
	Total int
	// Fixes are the fixes shown in full: all of them when paid, else the
	// first FreeVisible.
	Fixes []candidatestore.CVFix
	// LockedCount is Total minus the fixes shown.
	LockedCount int
}

// For returns the fixes view of the seeker whose platform profile id is
// profileID (the key the CV pipeline stores fixes under, and the subject
// the plan is resolved for).
func (s *Service) For(ctx context.Context, profileID string) (View, error) {
	if s == nil || s.Store == nil {
		return View{}, errors.New("cvfixes: service is not configured")
	}
	paid, err := s.Tier.Paid(ctx, profileID)
	if err != nil {
		return View{}, fmt.Errorf("%w: %w", ErrTierLookup, err)
	}
	rec, err := s.Store.Latest(ctx, profileID)
	if err != nil {
		return View{}, fmt.Errorf("cvfixes: %w", err)
	}
	v := View{Paid: paid, Fixes: []candidatestore.CVFix{}}
	if rec == nil || len(rec.Fixes) == 0 {
		return v, nil
	}
	v.Present = true
	v.CVVersion = rec.CVVersion
	v.Total = len(rec.Fixes)
	v.Fixes = rec.Fixes
	if !paid && len(v.Fixes) > FreeVisible {
		v.Fixes = v.Fixes[:FreeVisible]
	}
	v.LockedCount = v.Total - len(v.Fixes)
	return v, nil
}
