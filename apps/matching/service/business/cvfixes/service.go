// Package cvfixes is the business layer of GET /me/cv/fixes: a seeker's
// latest CV fixes, limited for the free plan on the server.
package cvfixes

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/util"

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

// Uploads reports the seeker's latest CV upload
// (candidatestore.CVJobRepository).
type Uploads interface {
	LatestReported(ctx context.Context, candidateID string) (*candidatestore.CVStructureJobRecord, error)
}

// TierResolver says whether the subject has an active plan. A nil
// *freetier.Gate satisfies it and fails closed (not paid).
type TierResolver interface {
	Paid(ctx context.Context, subject string) (bool, error)
}

// Advisor works the fixes out from the CV and target role as they are now
// (cvreport.Service): the same advice the paid report gives. ok is false
// when there is not enough CV to advise on.
type Advisor interface {
	Fixes(ctx context.Context, candidateID string) (fixes []candidatestore.CVFix, ok bool, err error)
}

// Service assembles the fixes view.
type Service struct {
	Store Store
	Tier  TierResolver
	// Uploads, when set, ties the fixes to the latest upload: fixes worked
	// out for an older CV are never shown as advice for a newer one.
	Uploads Uploads
	// Advisor, when set, replaces the stored fixes, which were worked out
	// when the CV was uploaded: for the job title on it, not the job the
	// seeker has since asked for. The stored ones stay the fallback.
	Advisor Advisor
}

// View is what one seeker may see.
type View struct {
	// Present is false when no fixes were worked out for the seeker's
	// current CV (no CV, it is still being read, or it could not be read).
	Present bool
	// Pending is true while the latest upload's fixes are still being
	// worked out; the client may ask again shortly.
	Pending   bool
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
	current, pending, err := s.forLatestUpload(ctx, profileID, rec)
	if err != nil {
		return View{}, err
	}
	v.Pending = pending
	if !current {
		return v, nil
	}
	fixes := rec.Fixes
	if s.Advisor != nil {
		now, ok, err := s.Advisor.Fixes(ctx, profileID)
		switch {
		case err != nil:
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Warn("cvfixes: advice not refreshed, showing the stored fixes")
		case ok:
			fixes = now
		}
	}
	if len(fixes) == 0 {
		return v, nil
	}
	v.Present = true
	v.CVVersion = rec.CVVersion
	v.Total = len(fixes)
	v.Fixes = fixes
	if !paid && len(v.Fixes) > FreeVisible {
		v.Fixes = v.Fixes[:FreeVisible]
	}
	v.LockedCount = v.Total - len(v.Fixes)
	return v, nil
}

// forLatestUpload reports whether rec belongs to the seeker's latest CV
// upload and, when it does not, whether that upload's fixes may still
// come. Without upload tracking (or for a CV uploaded before it) the
// stored fixes are taken as current.
func (s *Service) forLatestUpload(ctx context.Context, profileID string, rec *candidatestore.CVFixesRecord) (current, pending bool, err error) {
	if s.Uploads == nil {
		return rec != nil, false, nil
	}
	job, err := s.Uploads.LatestReported(ctx, profileID)
	if errors.Is(err, candidatestore.ErrCVStructureJobNotFound) {
		return rec != nil, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("cvfixes: latest upload: %w", err)
	}
	if job.CVVersion == 0 {
		// The upload's version was never recorded: nothing to compare.
		return rec != nil, false, nil
	}
	if rec != nil && rec.CVVersion == job.CVVersion {
		return true, false, nil
	}
	if rec != nil && rec.CVVersion > job.CVVersion {
		// The fixes claim a newer CV than the latest upload: not trusted.
		return false, false, nil
	}
	// The latest upload has no fixes yet. They follow its reading, unless
	// the reading failed (then none come).
	return false, job.Status != candidatestore.CVStructureFailed, nil
}
