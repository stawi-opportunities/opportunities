package v1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// MeSubscription is the JSON shape the candidate dashboard expects from
// GET /me/subscription. Field names match
// ui/app/src/api/candidates.ts:fetchMeSubscription so the frontend can
// drop the synchronous fallback once this ships.
//
// A paid plan is a monthly subscription (Kind "subscription", kept in
// service-billing; renews at NextChargeAt unless CancelAtPeriodEnd) or a
// one-month pass bought before subscriptions (Kind "pass"; never renews,
// CancelAtPeriodEnd means its reminders are off). AccessUntil is the end
// of the paid period either way.
//
// A paused plan (Status "paused", Kind "subscription", Renews false) is a
// monthly subscription whose period ended without a renewal: the free tier
// applies and the plan is kept; POST /billing/renew pays the outstanding
// renewal and restores it at once for a full month. PausedSince is when
// paid access ended.
type MeSubscription struct {
	Plan              *string `json:"plan"`
	Status            string  `json:"status"`
	AccessUntil       *string `json:"access_until,omitempty"`
	CancelAtPeriodEnd bool    `json:"cancel_at_period_end,omitempty"`
	// Kind is "subscription", "pass" or "" (no paid plan).
	Kind string `json:"kind"`
	// Renews is true when the plan will renew.
	Renews bool `json:"renews"`
	// NextChargeAt is when billing charges the next renewal (set only
	// when Renews). It can be earlier than AccessUntil: carried pass days
	// extend access past billing's period end.
	NextChargeAt *string `json:"next_charge_at,omitempty"`
	// PausedSince is when a paused plan's paid access ended (Status
	// "paused" only).
	PausedSince       *string  `json:"paused_since,omitempty"`
	Agent             *MeAgent `json:"agent,omitempty"`
	QueuedMatches     int      `json:"queued_matches"`
	DeliveredThisWeek int      `json:"delivered_this_week"`
	// Onboarding is the server's answer to "has this seeker given the
	// minimum we need to match them?" (domain.OnboardingMissing). The UI
	// sends an incomplete seeker to /onboarding/ before the dashboard; an
	// older backend omits it and the UI then does not force onboarding.
	Onboarding MeOnboardingStatus `json:"onboarding"`
}

// MeOnboardingStatus says whether onboarding is complete and, if not,
// which minimum answers are missing (domain.OnboardingNeed* keys).
type MeOnboardingStatus struct {
	Complete bool     `json:"complete"`
	Missing  []string `json:"missing"`
}

func onboardingStatusOf(c *domain.CandidateProfile) MeOnboardingStatus {
	missing := c.OnboardingMissing()
	return MeOnboardingStatus{Complete: len(missing) == 0, Missing: missing}
}

// MeAgent is the human-recruiter card surfaced to "managed"-plan
// candidates. Empty for self-serve tiers.
type MeAgent struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// CandidateProfileReader is the one resolver from the JWT sub (platform
// profile_id) to the job-seeker row every /me and /billing handler uses.
// The row's ID keys the checkout ledger; its MatchKey keys matches and
// the match index. *repository.CandidateRepository implements it. A nil
// row with a nil error means the profile has no job-seeker row yet.
type CandidateProfileReader interface {
	ResolveByProfileID(ctx context.Context, profileID string) (*domain.CandidateProfile, error)
}

// MatchSummarizer returns the dashboard's queued/delivered counters for
// one candidate. Implemented by *matching.Store; the interface lets
// tests substitute a deterministic stub.
type MatchSummarizer interface {
	// minScore is the match list's floor; 0 means its default.
	SubscriptionSummary(ctx context.Context, candidateID string, ready matching.ReadyFilter) (queued, deliveredThisWeek int, err error)
}

// SubscriptionDeps bundles the inputs SubscriptionHandler needs. A
// nil Matches summarizer is allowed — the route still serves the
// candidate's plan / status with both counters returned as zero. This
// preserves the dashboard contract on deployments that haven't enabled
// the Phase-4 matching stack yet.
type SubscriptionDeps struct {
	Candidates CandidateProfileReader
	Matches    MatchSummarizer
}

// SubscriptionHandler returns the JSON dashboard payload for the
// currently-authenticated candidate.
//
//	GET /me/subscription
//	JWT sub = platform profile_id
//	→ 200 { plan, status, queued_matches, delivered_this_week, ... }
//
// Wrap with httpmw.CandidateAuth before mounting. The wrapper puts the
// JWT subject (profile_id) into the request context.
func SubscriptionHandler(deps SubscriptionDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		// JWT sub is the platform profile_id — the only login identity.
		profileID := httpmw.CandidateFromContext(ctx)

		cand, err := loadCandidateByProfileID(ctx, deps.Candidates, profileID)
		if err != nil {
			log.WithError(err).WithField("profile_id", profileID).
				Error("me/subscription: candidate lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway,
				"candidate_lookup_failed", "could not load candidate profile")
			return
		}

		resp := MeSubscription{
			Plan:              planValue(cand),
			Status:            statusFromCandidate(cand),
			CancelAtPeriodEnd: cand != nil && cand.CancelAtPeriodEnd,
			Onboarding:        onboardingStatusOf(cand),
		}
		resp.Kind, resp.Renews = planKindOf(cand)
		if cand != nil && cand.CurrentPeriodEnd != nil {
			s := cand.CurrentPeriodEnd.UTC().Format(time.RFC3339)
			resp.AccessUntil = &s
		}
		if resp.Renews {
			resp.NextChargeAt = nextChargeOf(cand)
		}
		if resp.Status == billing.StatusPaused {
			resp.PausedSince = resp.AccessUntil
		}
		if deps.Matches != nil {
			queued, delivered, sumErr := deps.Matches.SubscriptionSummary(ctx, matchKeyOf(cand, profileID), matching.ReadyFilter{})
			if sumErr != nil {
				// Degrade to zeroes rather than 5xx. The dashboard
				// already renders a graceful state when counts are 0
				// and a wedged metrics query shouldn't take the whole
				// subscription panel down.
				log.WithError(sumErr).WithField("profile_id", profileID).
					Warn("me/subscription: summary query failed; returning zero counts")
			} else {
				resp.QueuedMatches = queued
				resp.DeliveredThisWeek = delivered
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// planKindOf reports whether the candidate's plan is a billing
// subscription (active, paused or suspended) or a one-month pass, and
// whether it renews (a paused plan renews only when its renewal is paid; a
// suspended one is on hold during a card dispute but billing keeps
// renewing it until its renewal is cancelled).
func planKindOf(c *domain.CandidateProfile) (kind string, renews bool) {
	if c == nil || !billing.HoldsPlan(string(c.Subscription)) {
		return "", false
	}
	if billing.Paused(string(c.Subscription)) {
		if c.HasBillingSubscription() {
			return "subscription", false
		}
		return "", false
	}
	if c.HasBillingSubscription() {
		return "subscription", !c.CancelAtPeriodEnd
	}
	return "pass", false
}

// nextChargeOf is billing's next renewal charge date for a subscriber:
// billing's own period end, else (a row mirrored before it was recorded)
// the access end less the carried pass days.
func nextChargeOf(c *domain.CandidateProfile) *string {
	var at time.Time
	switch {
	case c.BillingPeriodEnd != nil:
		at = *c.BillingPeriodEnd
	case c.CurrentPeriodEnd != nil:
		at = c.CurrentPeriodEnd.Add(-time.Duration(c.BillingCarrySeconds) * time.Second)
	default:
		return nil
	}
	s := at.UTC().Format(time.RFC3339)
	return &s
}

// loadCandidateByProfileID resolves the job-seeker for a platform
// profile_id (JWT sub). nil reader or no row: nil, nil.
func loadCandidateByProfileID(ctx context.Context, r CandidateProfileReader, profileID string) (*domain.CandidateProfile, error) {
	if r == nil {
		return nil, nil
	}
	cand, err := r.ResolveByProfileID(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("resolve candidate for profile %s: %w", profileID, err)
	}
	return cand, nil
}

// matchKeyOf is the key the candidate's matches are stored under; the JWT
// sub when the profile has no job-seeker row yet.
func matchKeyOf(cand *domain.CandidateProfile, profileID string) string {
	if k := cand.MatchKey(); k != "" {
		return k
	}
	return profileID
}

// ledgerKeysOf is every candidate_id the candidate's checkout ledger rows
// may carry: the product candidate id, and the profile id that rows
// written before checkout keyed on the product id use.
func ledgerKeysOf(cand *domain.CandidateProfile, profileID string) []string {
	keys := []string{}
	if cand != nil && strings.TrimSpace(cand.ID) != "" {
		keys = append(keys, cand.ID)
	}
	if p := strings.TrimSpace(profileID); p != "" && !slices.Contains(keys, p) {
		keys = append(keys, p)
	}
	return keys
}

// planValue maps the persisted PlanID to the dashboard's nullable
// `plan` field. An empty string on the candidate row means "no plan
// chosen yet" and the dashboard renders the "Choose a plan" CTA;
// returning *string lets the JSON encoder emit `null` for that case.
func planValue(c *domain.CandidateProfile) *string {
	if c == nil {
		return nil
	}
	p := strings.TrimSpace(c.PlanID)
	if p == "" {
		return nil
	}
	return &p
}

// statusFromCandidate is billing.DashboardStatus for a candidate row (nil:
// "none").
func statusFromCandidate(c *domain.CandidateProfile) string {
	if c == nil {
		return "none"
	}
	return billing.DashboardStatus(string(c.Subscription))
}

// FreeTierSummaries caps an unpaid candidate's match counters at what the
// free tier shows (visible + locked preview), so GET /me/subscription and
// GET /billing/usage-history never reveal how many matches lie beyond it.
// A nil Gate is not paid, as everywhere.
type FreeTierSummaries struct {
	Inner MatchSummarizer
	Gate  *freetier.Gate
}

// SubscriptionSummary implements MatchSummarizer.
func (f FreeTierSummaries) SubscriptionSummary(ctx context.Context, candidateID string, ready matching.ReadyFilter) (queued, deliveredThisWeek int, err error) {
	paid, err := f.Gate.Paid(ctx, candidateID)
	if err != nil {
		return 0, 0, err
	}
	if !paid {
		// The free shortlist's own floor and freshness.
		ready = matching.ReadyFilter{MinScore: matching.DefaultFreeShortlistMinScore, CurrentProfile: true}
		if f.Gate != nil {
			ready.MinScore = f.Gate.MinScore
		}
	}
	queued, deliveredThisWeek, err = f.Inner.SubscriptionSummary(ctx, candidateID, ready)
	if err != nil {
		return 0, 0, err
	}
	if !paid {
		most := f.Gate.Lim().VisibleMatches + f.Gate.Lim().LockedPreview
		queued, deliveredThisWeek = min(queued, most), min(deliveredThisWeek, most)
	}
	return queued, deliveredThisWeek, nil
}
