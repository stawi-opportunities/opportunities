// Package freetier enforces, on the server, what a signed-in user who has not
// paid gets: their top 1 to 3 matches (ui/data/free_tier.json visibleMatches,
// shipped as 1) with each fit reason, an opaque count of locked ones, no fit
// score or direct apply, a cap on saved jobs and a delayed sample-match
// teaser instead of match alerts. The limits come from ui/data/free_tier.json,
// the same file the UI renders them from.
package freetier

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/ui"
)

// Limits is ui/data/free_tier.json.
type Limits struct {
	// VisibleMatches are shown in full (their top matches with reasons;
	// ui/data/free_tier.json ships 1, within the 1 to 3 range).
	VisibleMatches int `json:"visibleMatches"`
	// LockedPreview caps the locked count shown after them.
	LockedPreview int `json:"lockedPreview"`
	// AlertDelayHours delays every match alert.
	AlertDelayHours int `json:"alertDelayHours"`
	// SavedJobsLimit caps saved jobs.
	SavedJobsLimit int `json:"savedJobsLimit"`
	// DirectApply keeps the apply URL on matches and saved jobs.
	DirectApply bool `json:"directApply"`
	// FitScore keeps the per-job fit score.
	FitScore bool `json:"fitScore"`
	// ATSReportFullMatches gives an unpaid buyer of the one-time ATS report
	// every matched job with scores and apply links. False: the report
	// covers only their free shortlist, without scores or apply links, plus
	// the locked count.
	ATSReportFullMatches bool `json:"atsReportFullMatches"`
}

// AlertDelay is how long a match alert waits.
func (l Limits) AlertDelay() time.Duration { return time.Duration(l.AlertDelayHours) * time.Hour }

// Parse reads and validates a free_tier.json document. Every limit must be
// present and none may be negative.
func Parse(raw []byte) (Limits, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Limits{}, fmt.Errorf("free tier: %w", err)
	}
	for _, k := range []string{"visibleMatches", "lockedPreview", "alertDelayHours", "savedJobsLimit"} {
		if _, ok := probe[k]; !ok {
			return Limits{}, fmt.Errorf("free tier: %s is missing", k)
		}
	}
	var l Limits
	if err := json.Unmarshal(raw, &l); err != nil {
		return Limits{}, fmt.Errorf("free tier: %w", err)
	}
	if l.VisibleMatches < 0 || l.LockedPreview < 0 || l.AlertDelayHours < 0 || l.SavedJobsLimit < 0 {
		return Limits{}, errors.New("free tier: limits must not be negative")
	}
	if l.VisibleMatches > 3 {
		return Limits{}, errors.New("free tier: visibleMatches must be 0 to 3")
	}
	return l, nil
}

var defaultLimits = func() Limits {
	l, err := Parse(ui.FreeTierJSON)
	if err != nil {
		panic(err) // the embedded file is checked by TestDefault_IsUIDataFreeTier
	}
	return l
}()

// Default returns the limits of the embedded ui/data/free_tier.json.
func Default() Limits { return defaultLimits }

// TierResolver says whether the authenticated subject has paid.
type TierResolver interface {
	Paid(ctx context.Context, subject string) (bool, error)
}

// ShortlistSource computes the free shortlist. *matching.Store implements it.
type ShortlistSource interface {
	FreeShortlist(ctx context.Context, candidateID string, visible, lockedPreview int, minScore float64) (matching.FreeShortlist, error)
}

// SQLTier resolves the subscription from candidate_profiles. The subject is
// the JWT sub (profile_id) or the product candidate id; an unknown subject
// has not paid.
type SQLTier struct{ DB *sql.DB }

// Paid implements TierResolver with billing.Entitled, the rule behind
// GET /me/subscription's status.
func (r SQLTier) Paid(ctx context.Context, subject string) (bool, error) {
	if r.DB == nil {
		return false, errors.New("free tier: no database")
	}
	var sub string
	err := r.DB.QueryRowContext(ctx, `
SELECT COALESCE(subscription, '')
  FROM candidate_profiles
 WHERE (profile_id = $1 OR id = $1) AND deleted_at IS NULL
 ORDER BY CASE WHEN profile_id = $1 THEN 0 ELSE 1 END
 LIMIT 1`, subject).Scan(&sub)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("free tier: subscription lookup: %w", err)
	}
	return billing.Entitled(sub), nil
}

type everyonePaid struct{}

func (everyonePaid) Paid(context.Context, string) (bool, error) { return true, nil }

// AllPaid is a gate that treats every subject as paid: the explicit opt-out
// for tests and tools that exercise the paid product. Production wires a
// SQLTier gate.
func AllPaid() *Gate {
	return &Gate{Limits: Default(), Tier: everyonePaid{}, Shortlist: noShortlist{}}
}

type noShortlist struct{}

func (noShortlist) FreeShortlist(context.Context, string, int, int, float64) (matching.FreeShortlist, error) {
	return matching.FreeShortlist{}, nil
}

// Gate applies the limits to one request.
type Gate struct {
	Limits    Limits
	Tier      TierResolver
	Shortlist ShortlistSource
	// MinScore is the shortlist's quality floor (MATCHING_MIN_SCORE);
	// unset or out of range: matching.DefaultFreeShortlistMinScore. The
	// unlocked rows and the locked count use the same floor.
	MinScore float64
}

// View is what one candidate may see.
type View struct {
	Paid        bool
	Limits      Limits
	LockedCount int
	// Rows are an unpaid view's unlocked matches, best first.
	Rows []matching.FreeShortlistRow
	// MinScore is the floor an unpaid view's shortlist was computed at.
	MinScore float64
	unlocked map[string]bool
}

// View resolves the subject's tier and, for an unpaid one, the shortlist of
// candidateID (the key their matches are stored under). A nil gate fails
// closed: unpaid, with nothing unlocked.
func (g *Gate) View(ctx context.Context, subject, candidateID string) (View, error) {
	if g == nil {
		return View{Limits: Default(), MinScore: matching.DefaultFreeShortlistMinScore, unlocked: map[string]bool{}}, nil
	}
	if g.Tier == nil || g.Shortlist == nil {
		return View{}, errors.New("free tier: gate is not configured")
	}
	paid, err := g.Tier.Paid(ctx, subject)
	if err != nil {
		return View{}, err
	}
	if paid {
		return View{Paid: true, Limits: g.Limits}, nil
	}
	sl, err := g.Shortlist.FreeShortlist(ctx, candidateID, g.Limits.VisibleMatches, g.Limits.LockedPreview, g.MinScore)
	if err != nil {
		return View{}, err
	}
	v := View{Limits: g.Limits, LockedCount: sl.LockedCount, Rows: sl.Rows,
		MinScore: sl.MinScore, unlocked: make(map[string]bool, len(sl.Unlocked))}
	for _, id := range sl.Unlocked {
		v.unlocked[id] = true
	}
	return v, nil
}

// Lim returns the gate's limits; a nil gate has the shipped defaults.
func (g *Gate) Lim() Limits {
	if g == nil {
		return Default()
	}
	return g.Limits
}

// Paid resolves only the tier (no shortlist). A nil gate is not paid.
func (g *Gate) Paid(ctx context.Context, subject string) (bool, error) {
	if g == nil {
		return false, nil
	}
	if g.Tier == nil {
		return false, errors.New("free tier: gate is not configured")
	}
	return g.Tier.Paid(ctx, subject)
}

// Allows reports whether the match on opportunityID is shown in full.
func (v View) Allows(opportunityID string) bool { return v.Paid || v.unlocked[opportunityID] }

// Unlocked lists the opportunity ids of an unpaid view's unlocked matches
// (never nil; empty when none or when paid).
func (v View) Unlocked() []string {
	out := make([]string, 0, len(v.unlocked))
	for id := range v.unlocked {
		out = append(out, id)
	}
	return out
}

// ShowFitScore reports whether fit scores are served.
func (v View) ShowFitScore() bool { return v.Paid || v.Limits.FitScore }

// ShowDirectApply reports whether apply URLs are served on matches and saved jobs.
func (v View) ShowDirectApply() bool { return v.Paid || v.Limits.DirectApply }

// SavedJobsCap is the saved-jobs allowance; unlimited for a paid user.
func (v View) SavedJobsCap() (limit int, unlimited bool) {
	if v.Paid {
		return 0, true
	}
	return v.Limits.SavedJobsLimit, false
}
