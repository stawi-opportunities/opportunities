package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fakeCandidateReader struct {
	candidate *domain.CandidateProfile
	err       error
	calledID  string
}

func (f *fakeCandidateReader) ResolveByProfileID(_ context.Context, id string) (*domain.CandidateProfile, error) {
	f.calledID = id
	return f.candidate, f.err
}

type fakeMatchSummarizer struct {
	queued    int
	delivered int
	err       error
	calledID  string
}

func (f *fakeMatchSummarizer) SubscriptionSummary(_ context.Context, candidateID string, _ matching.ReadyFilter) (int, int, error) {
	f.calledID = candidateID
	return f.queued, f.delivered, f.err
}

// withCandidate returns an *http.Request as if it had passed through
// httpmw.CandidateAuth — i.e. the candidate ID header is set so the
// inner handler can read it from context after wrapping.
func withCandidate(t *testing.T, candidateID string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/me/subscription", nil)
	req.Header.Set("X-Candidate-ID", candidateID)
	return req
}

func TestSubscriptionHandler_StatusMapping(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		candidate      *domain.CandidateProfile
		wantStatus     string
		wantPlanIsNull bool
		wantPlanValue  string
	}{
		{
			name:           "free → none, no plan",
			candidate:      &domain.CandidateProfile{Subscription: domain.SubscriptionFree, PlanID: ""},
			wantStatus:     "none",
			wantPlanIsNull: true,
		},
		{
			name:          "trial → active, plan surfaced",
			candidate:     &domain.CandidateProfile{Subscription: domain.SubscriptionTrial, PlanID: "starter"},
			wantStatus:    "active",
			wantPlanValue: "starter",
		},
		{
			name:          "paid → active",
			candidate:     &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "pro"},
			wantStatus:    "active",
			wantPlanValue: "pro",
		},
		{
			name:          "past_due → paused (period ended unpaid; plan kept)",
			candidate:     &domain.CandidateProfile{Subscription: domain.SubscriptionPastDue, PlanID: "starter"},
			wantStatus:    "paused",
			wantPlanValue: "starter",
		},
		{
			name:          "legacy active string → active",
			candidate:     &domain.CandidateProfile{Subscription: "active", PlanID: "starter"},
			wantStatus:    "active",
			wantPlanValue: "starter",
		},
		{
			// The tier alone decides: a demoted (lapsed) subscriber keeps the
			// subscription id as the billing link and is not paid.
			name: "subscription id without a paid tier is not paid",
			candidate: &domain.CandidateProfile{
				Subscription:   "free",
				SubscriptionID: "sub_abc",
				PlanID:         "starter",
			},
			wantStatus:    "none",
			wantPlanValue: "starter",
		},
		{
			name:          "cancelled → cancelled (plan retained for renewal CTA)",
			candidate:     &domain.CandidateProfile{Subscription: domain.SubscriptionCancelled, PlanID: "pro"},
			wantStatus:    "cancelled",
			wantPlanValue: "pro",
		},
		{
			name:           "missing candidate → none with null plan",
			candidate:      nil,
			wantStatus:     "none",
			wantPlanIsNull: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			candReader := &fakeCandidateReader{candidate: tc.candidate}
			matches := &fakeMatchSummarizer{queued: 3, delivered: 7}
			h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
				Candidates: candReader,
				Matches:    matches,
			}))

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, withCandidate(t, "cand_1"))

			require.Equal(t, http.StatusOK, rec.Code)
			var got v1.MeSubscription
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, tc.wantStatus, got.Status)
			if tc.wantPlanIsNull {
				require.Nil(t, got.Plan)
			} else {
				require.NotNil(t, got.Plan)
				require.Equal(t, tc.wantPlanValue, *got.Plan)
			}
			require.Equal(t, 3, got.QueuedMatches)
			require.Equal(t, 7, got.DeliveredThisWeek)
			require.Equal(t, "cand_1", candReader.calledID)
			require.Equal(t, "cand_1", matches.calledID)
		})
	}
}

func TestSubscriptionHandler_CandidateLookupErrorReturnsProblemJSON(t *testing.T) {
	t.Parallel()
	candReader := &fakeCandidateReader{err: errors.New("db down")}
	h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
		Candidates: candReader,
		Matches:    &fakeMatchSummarizer{},
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withCandidate(t, "cand_lookup_err"))

	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Equal(t, "application/problem+json", rec.Header().Get("Content-Type"))
	require.Contains(t, rec.Body.String(), "candidate_lookup_failed")
}

func TestSubscriptionHandler_NilMatchesDegradesToZeroCounts(t *testing.T) {
	t.Parallel()
	// Deployments without the Phase-4 matching stack pass nil for
	// Matches. The handler must still serve plan/status; counts
	// fall back to zero rather than 5xx.
	candReader := &fakeCandidateReader{
		candidate: &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "pro"},
	}
	h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
		Candidates: candReader,
		Matches:    nil,
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withCandidate(t, "cand_no_matches"))

	require.Equal(t, http.StatusOK, rec.Code)
	var got v1.MeSubscription
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "active", got.Status)
	require.Equal(t, 0, got.QueuedMatches)
	require.Equal(t, 0, got.DeliveredThisWeek)
}

func TestSubscriptionHandler_SummaryErrorReturnsZeroCountsNotFailure(t *testing.T) {
	t.Parallel()
	// A wedged metrics query shouldn't bring down the panel — the
	// dashboard already tolerates zero counts via its own fallback.
	candReader := &fakeCandidateReader{
		candidate: &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "pro"},
	}
	matches := &fakeMatchSummarizer{err: errors.New("connection refused")}
	h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
		Candidates: candReader,
		Matches:    matches,
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withCandidate(t, "cand_summary_err"))

	require.Equal(t, http.StatusOK, rec.Code)
	var got v1.MeSubscription
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "active", got.Status)
	require.Equal(t, 0, got.QueuedMatches)
	require.Equal(t, 0, got.DeliveredThisWeek)
}

func TestSubscriptionHandler_BlankPlanRendersAsNullJSON(t *testing.T) {
	t.Parallel()
	candReader := &fakeCandidateReader{
		candidate: &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "   "},
	}
	h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
		Candidates: candReader,
		Matches:    &fakeMatchSummarizer{},
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withCandidate(t, "cand_blank_plan"))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"plan":null`)
}

// A candidate whose product id differs from the profile id (every row
// created since they were separated) reads its counters under the match key
// (profile id) and sees when its pass ends — never renewal wording.
func TestSubscriptionHandler_ProductIDDiffersFromProfileID(t *testing.T) {
	t.Parallel()
	end := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	cand := &domain.CandidateProfile{
		ProfileID: "prof_1", Subscription: domain.SubscriptionPaid, PlanID: "starter",
		CurrentPeriodEnd: &end,
	}
	cand.ID = "d4cand0000000000xid1"
	candReader := &fakeCandidateReader{candidate: cand}
	matches := &fakeMatchSummarizer{queued: 4, delivered: 2}
	h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
		Candidates: candReader,
		Matches:    matches,
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withCandidate(t, "prof_1"))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "prof_1", candReader.calledID)
	require.Equal(t, "prof_1", matches.calledID, "matches are keyed by the profile id")
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "2026-12-29T10:00:00Z", got["access_until"])
	require.NotContains(t, got, "renews_at")
	require.Equal(t, float64(4), got["queued_matches"])
}

// GET /me/subscription carries the server's onboarding verdict: the UI
// sends an incomplete seeker to onboarding before the dashboard, whatever
// their subscription, and never decides completeness from local state.
func TestSubscriptionHandler_OnboardingStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		candidate    *domain.CandidateProfile
		wantComplete bool
		wantMissing  []string
	}{
		{name: "new sign-in, no job-seeker row", candidate: nil, wantMissing: []string{"target_job_title", "country"}},
		{name: "abandoned after the job question", candidate: &domain.CandidateProfile{TargetJobTitle: "Cook"}, wantMissing: []string{"country"}},
		{name: "paid but created before onboarding existed", candidate: &domain.CandidateProfile{
			Subscription: domain.SubscriptionPaid, PlanID: "starter"}, wantMissing: []string{"target_job_title", "country"}},
		{name: "complete without a CV", candidate: &domain.CandidateProfile{
			PreferredRoles: "Watchman", PreferredCountries: "KE"}, wantComplete: true, wantMissing: []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
				Candidates: &fakeCandidateReader{candidate: tc.candidate},
			}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, withCandidate(t, "prof_1"))

			require.Equal(t, http.StatusOK, rec.Code)
			var body struct {
				Onboarding *struct {
					Complete bool     `json:"complete"`
					Missing  []string `json:"missing"`
				} `json:"onboarding"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.NotNil(t, body.Onboarding, "onboarding is always present on this backend")
			require.Equal(t, tc.wantComplete, body.Onboarding.Complete)
			require.Equal(t, tc.wantMissing, body.Onboarding.Missing, "missing is [] not null when complete")
		})
	}
}

// A subscriber's next charge is billing's period end, not the access end
// that carried pass days extend; nothing renews, nothing is charged.
func TestSubscriptionHandler_NextChargeIsBillingsPeriodEnd(t *testing.T) {
	t.Parallel()
	billingEnd := time.Date(2027, 1, 3, 12, 0, 0, 0, time.UTC)
	carry := 5 * 24 * time.Hour
	access := billingEnd.Add(carry)
	tests := []struct {
		name       string
		candidate  *domain.CandidateProfile
		wantRenews bool
		wantCharge string
		wantAccess string
	}{
		{
			name: "carried pass days: renews on billing's date, access runs on",
			candidate: &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "starter",
				BillingSubscriptionID: "sub_1", CurrentPeriodEnd: &access, BillingPeriodEnd: &billingEnd,
				BillingCarrySeconds: int64(carry / time.Second)},
			wantRenews: true, wantCharge: billingEnd.Format(time.RFC3339), wantAccess: access.Format(time.RFC3339),
		},
		{
			name: "billing period end not yet mirrored: access end less the carry",
			candidate: &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "starter",
				BillingSubscriptionID: "sub_1", CurrentPeriodEnd: &access, BillingCarrySeconds: int64(carry / time.Second)},
			wantRenews: true, wantCharge: billingEnd.Format(time.RFC3339), wantAccess: access.Format(time.RFC3339),
		},
		{
			name: "renewal cancelled: no next charge",
			candidate: &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "starter",
				BillingSubscriptionID: "sub_1", CurrentPeriodEnd: &access, BillingPeriodEnd: &billingEnd,
				CancelAtPeriodEnd: true},
			wantAccess: access.Format(time.RFC3339),
		},
		{
			name: "one-month pass: never charged again",
			candidate: &domain.CandidateProfile{Subscription: domain.SubscriptionPaid, PlanID: "starter",
				SubscriptionID: "chk_pass", CurrentPeriodEnd: &access},
			wantAccess: access.Format(time.RFC3339),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
				Candidates: &fakeCandidateReader{candidate: tc.candidate},
			}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, withCandidate(t, "cand_charge"))
			require.Equal(t, http.StatusOK, rec.Code)
			var got v1.MeSubscription
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, tc.wantRenews, got.Renews)
			require.NotNil(t, got.AccessUntil)
			require.Equal(t, tc.wantAccess, *got.AccessUntil, "access until stays the period end")
			if tc.wantCharge == "" {
				require.Nil(t, got.NextChargeAt)
				return
			}
			require.NotNil(t, got.NextChargeAt)
			require.Equal(t, tc.wantCharge, *got.NextChargeAt)
		})
	}
}

func TestSubscriptionHandler_PausedSubscription(t *testing.T) {
	t.Parallel()
	ended := time.Date(2027, 1, 3, 10, 0, 0, 0, time.UTC)
	cand := &domain.CandidateProfile{
		ProfileID: "cand_1", Subscription: domain.SubscriptionPastDue, PlanID: "starter",
		BillingSubscriptionID: "sub_1", CurrentPeriodEnd: &ended, BillingPeriodEnd: &ended,
	}
	cand.ID = "cand_1"
	h := httpmw.NewCandidateAuth(nil)(v1.SubscriptionHandler(v1.SubscriptionDeps{
		Candidates: &fakeCandidateReader{candidate: cand},
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withCandidate(t, "cand_1"))
	require.Equal(t, http.StatusOK, rec.Code)
	var got v1.MeSubscription
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "paused", got.Status)
	require.Equal(t, "subscription", got.Kind)
	require.False(t, got.Renews)
	require.Nil(t, got.NextChargeAt, "a paused plan does not renew on its own")
	require.NotNil(t, got.PausedSince)
	require.Equal(t, "2027-01-03T10:00:00Z", *got.PausedSince)
	require.Equal(t, "starter", *got.Plan)
}
