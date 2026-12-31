//go:build integration

package applyengine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type countingInternal struct {
	calls int
	appID string
}

func (c *countingInternal) ApplyInternal(_ context.Context, _ applyengine.InternalApplyRequest) (applyengine.InternalApplyResult, error) {
	c.calls++
	if c.calls == 1 {
		return applyengine.InternalApplyResult{ApplicationID: c.appID, Created: true, Status: "active", Stage: "applied"}, nil
	}
	return applyengine.InternalApplyResult{ApplicationID: c.appID, Created: false, Status: "active", Stage: "applied"}, nil
}

type failingInternal struct{}

func (failingInternal) ApplyInternal(context.Context, applyengine.InternalApplyRequest) (applyengine.InternalApplyResult, error) {
	return applyengine.InternalApplyResult{}, errors.New("ats unavailable")
}

func newTestService(t *testing.T, internal applyengine.InternalSubmitter) (*applyengine.Service, *applyengine.Store) {
	t.Helper()
	db := testhelpers.PostgresContainer(t, context.Background())
	st := applyengine.NewStore(db)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	idSeq := 0
	svc := &applyengine.Service{
		Registry: func() *applyengine.Registry {
			reg := applyengine.NewRegistry()
			require.NoError(t, reg.Register(&applyengine.InternalAdapter{Submitter: internal}))
			require.NoError(t, reg.Register(applyengine.ATSAdapter{Platform: "greenhouse"}))
			require.NoError(t, reg.RegisterFallback(applyengine.ExternalAdapter{}))
			return reg
		}(),
		Store: st,
		Now:   func() time.Time { return now },
		NewID: func() string {
			idSeq++
			return "attempt_" + string(rune('a'+idSeq))
		},
	}
	return svc, st
}

func TestServiceConsentAndPreferences(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t, &countingInternal{appID: "app_1"})

	p, err := svc.GetPreferences(ctx, "cand_1")
	require.NoError(t, err)
	require.False(t, p.Enabled)

	_, err = svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{Enabled: true, ConsentVersion: applyengine.ConsentVersion})
	require.ErrorIs(t, err, applyengine.ErrConsentRequired, "accept must be explicit")
	_, err = svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{Enabled: true, Accept: true, ConsentVersion: "old_version"})
	require.ErrorIs(t, err, applyengine.ErrConsentRequired)

	p, err = svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{
		Enabled: true, Accept: true, ConsentVersion: applyengine.ConsentVersion,
	})
	require.NoError(t, err)
	require.True(t, p.Enabled)
	require.NotNil(t, p.ConsentAt)
	require.Equal(t, applyengine.ConsentVersion, p.ConsentVersion)

	p, err = svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{Enabled: false})
	require.NoError(t, err)
	require.False(t, p.Enabled)
	require.Nil(t, p.ConsentAt)
	require.Empty(t, p.ConsentVersion)
}

func TestServicePlanAndSubmitEnforcementIdempotencyAndNoDuplicates(t *testing.T) {
	ctx := context.Background()
	internal := &countingInternal{appID: "app_1"}
	svc, st := newTestService(t, internal)
	var timelineCalls []string
	svc.Timeline = func(_ context.Context, _ string, appID string, status applyengine.AttemptStatus, _ map[string]any) {
		timelineCalls = append(timelineCalls, appID+":"+string(status))
	}
	_, err := svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{
		Enabled: true, Accept: true, ConsentVersion: applyengine.ConsentVersion,
	})
	require.NoError(t, err)

	opp := applyengine.Opportunity{
		ID: "opp_1", Title: "Operations Supervisor", Employer: "Acme",
		ApplyChannel: "stawi_hire", Source: "stawi_hire", ATSJobID: "job_1",
	}
	cand := applyengine.CandidateInfo{Name: "Amina", CurrentTitle: "Operations Supervisor", Summary: "Warehouse operations", Skills: []string{"Logistics"}}

	// Plan preview is explicit and does not create an attempt.
	plan, err := svc.Plan(ctx, applyengine.PlanInput{CandidateID: "cand_1", Opportunity: opp, Candidate: cand})
	require.NoError(t, err)
	require.Equal(t, applyengine.ModeAutoSubmit, plan.Mode)
	require.True(t, plan.OptedIn)
	require.True(t, plan.ConsentRecorded)
	require.Equal(t, "Amina", plan.Pack.Name)
	subs, err := st.ListAttempts(ctx, "cand_1", 10)
	require.NoError(t, err)
	require.Empty(t, subs)

	// Consent/confirmation enforcement.
	_, err = svc.Submit(ctx, applyengine.SubmitInput{CandidateID: "cand_1", Opportunity: opp, Candidate: cand, IdempotencyKey: "k1", Confirmed: true, Consent: false})
	require.ErrorIs(t, err, applyengine.ErrConsentRequired)
	_, err = svc.Submit(ctx, applyengine.SubmitInput{CandidateID: "cand_1", Opportunity: opp, Candidate: cand, IdempotencyKey: "k1", Confirmed: false, Consent: true})
	require.ErrorIs(t, err, applyengine.ErrConfirmRequired)
	_, err = svc.Submit(ctx, applyengine.SubmitInput{CandidateID: "cand_1", Opportunity: opp, Candidate: cand, Confirmed: true, Consent: true})
	require.ErrorIs(t, err, applyengine.ErrIdempotencyKey)

	// Explicit submission creates one attempt and calls the adapter once.
	sub, err := svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: opp, Candidate: cand, IdempotencyKey: "k1",
		Confirmed: true, Consent: true, CoverNote: "Available immediately",
	})
	require.NoError(t, err)
	require.Equal(t, applyengine.StatusSubmitted, sub.Status)
	require.Equal(t, "app_1", sub.ApplicationID)
	require.False(t, sub.Replayed)
	require.Equal(t, 1, internal.calls)
	require.Len(t, sub.Events, 2)
	require.Equal(t, []string{"app_1:submitted"}, timelineCalls)
	require.NotNil(t, sub.Result)
	require.Equal(t, true, sub.Result["submitted"])
	require.Equal(t, true, sub.Result["created"])

	// Same key retries replay the stored attempt; adapter is not called again.
	replay, err := svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: opp, Candidate: cand, IdempotencyKey: "k1",
		Confirmed: true, Consent: true,
	})
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	require.Equal(t, sub.AttemptID, replay.AttemptID)
	require.Equal(t, 1, internal.calls)
	require.Len(t, replay.Events, 2)

	// Even after withdrawing consent, an idempotent replay returns the stored result.
	_, err = svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{Enabled: false})
	require.NoError(t, err)
	replay, err = svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: opp, Candidate: cand, IdempotencyKey: "k1",
		Confirmed: true, Consent: true,
	})
	require.NoError(t, err)
	require.True(t, replay.Replayed)

	// New explicit attempts need the current opt-in again.
	_, err = svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: opp, Candidate: cand, IdempotencyKey: "k2",
		Confirmed: true, Consent: true,
	})
	require.ErrorIs(t, err, applyengine.ErrNotOptedIn)
	_, err = svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{
		Enabled: true, Accept: true, ConsentVersion: applyengine.ConsentVersion,
	})
	require.NoError(t, err)

	// A second explicit key for the same job gets the existing application,
	// never a duplicate (adapter contract returns created=false).
	second, err := svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: opp, Candidate: cand, IdempotencyKey: "k2",
		Confirmed: true, Consent: true,
	})
	require.NoError(t, err)
	require.Equal(t, applyengine.StatusAlreadyApplied, second.Status)
	require.Equal(t, "app_1", second.ApplicationID)
	require.Equal(t, 2, internal.calls)
	all, err := st.ListAttempts(ctx, "cand_1", 10)
	require.NoError(t, err)
	require.Len(t, all, 2, "two distinct idempotency keys, no duplicate row for k1")
	// Second application attempt shouldn't overwrite first.
	firstStored, err := st.GetAttempt(ctx, "cand_1", sub.AttemptID)
	require.NoError(t, err)
	require.Equal(t, applyengine.StatusSubmitted, firstStored.Status)
	// Ownership isolation.
	_, err = svc.GetAttempt(ctx, "cand_2", sub.AttemptID)
	require.ErrorIs(t, err, applyengine.ErrNotFound)

	// Closed jobs are refused without creating attempt rows.
	countBefore, _ := st.ListAttempts(ctx, "cand_1", 10)
	closed := opp
	closed.Closed = true
	_, err = svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: closed, Candidate: cand, IdempotencyKey: "k_closed",
		Confirmed: true, Consent: true,
	})
	require.ErrorIs(t, err, applyengine.ErrJobClosed)
	countAfter, _ := st.ListAttempts(ctx, "cand_1", 10)
	require.Len(t, countAfter, len(countBefore))

	// External job: honest external deeplink plan and result, never submitted.
	ext := applyengine.Opportunity{ID: "opp_ext", Title: "Clerk", ApplyURL: "https://careers.example/jobs/9", Source: "external"}
	extPlan, err := svc.Plan(ctx, applyengine.PlanInput{CandidateID: "cand_1", Opportunity: ext, Candidate: cand})
	require.NoError(t, err)
	require.Equal(t, applyengine.ModeExternalDeeplink, extPlan.Mode)
	require.False(t, extPlan.Capabilities.SupportsServerSubmit)
	extSub, err := svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: ext, Candidate: cand, IdempotencyKey: "k_ext",
		Confirmed: true, Consent: true,
	})
	require.NoError(t, err)
	require.Equal(t, applyengine.StatusExternalDeeplink, extSub.Status)
	require.Empty(t, extSub.ApplicationID)
	require.Equal(t, false, extSub.Result["submitted"])
	require.Equal(t, "https://careers.example/jobs/9", extSub.Result["apply_url"])

	// Detected ATS platform: assisted prepare, never server submit.
	ats := applyengine.Opportunity{ID: "opp_ats", Title: "Engineer", ApplyURL: "https://boards.greenhouse.io/acme/jobs/123", Source: "external"}
	atsPlan, err := svc.Plan(ctx, applyengine.PlanInput{CandidateID: "cand_1", Opportunity: ats, Candidate: cand})
	require.NoError(t, err)
	require.Equal(t, applyengine.ModeAssistedPrepare, atsPlan.Mode)
	atsSub, err := svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: ats, Candidate: cand, IdempotencyKey: "k_ats",
		Confirmed: true, Consent: true,
	})
	require.NoError(t, err)
	require.Equal(t, applyengine.StatusPrepared, atsSub.Status)
	require.Empty(t, atsSub.ApplicationID)
	require.Equal(t, false, atsSub.Result["submitted"])

	// Unsupported external (no valid apply URL) refuses submit.
	unsupported := applyengine.Opportunity{ID: "opp_bad", Title: "Clerk", ApplyURL: "javascript:alert(1)", Source: "external"}
	badPlan, err := svc.Plan(ctx, applyengine.PlanInput{CandidateID: "cand_1", Opportunity: unsupported, Candidate: cand})
	require.NoError(t, err)
	require.Equal(t, applyengine.ModeUnsupported, badPlan.Mode)
	require.False(t, badPlan.Eligible)
	_, err = svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: unsupported, Candidate: cand, IdempotencyKey: "k_bad",
		Confirmed: true, Consent: true,
	})
	require.ErrorIs(t, err, applyengine.ErrUnsupported)

	// GetAttempt includes status check from adapter.
	got, err := svc.GetAttempt(ctx, "cand_1", sub.AttemptID)
	require.NoError(t, err)
	require.NotNil(t, got.AdapterStatus)
	require.Equal(t, applyengine.StatusSubmitted, got.AdapterStatus.Status)
}

func TestServiceFailedSubmissionPersistsHistory(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService(t, failingInternal{})
	_, err := svc.UpdatePreferences(ctx, "cand_1", applyengine.UpdatePreferencesInput{
		Enabled: true, Accept: true, ConsentVersion: applyengine.ConsentVersion,
	})
	require.NoError(t, err)
	opp := applyengine.Opportunity{ID: "opp_1", Title: "Cook", ApplyChannel: "stawi_post", ATSJobID: "job_1"}
	sub, err := svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: opp, IdempotencyKey: "k_fail",
		Confirmed: true, Consent: true,
	})
	require.Error(t, err)
	require.Equal(t, applyengine.StatusFailed, sub.Status)
	require.NotEmpty(t, sub.Error)
	require.Len(t, sub.Events, 2)
	require.Equal(t, string(applyengine.StatusPending), sub.Events[0].Status)
	require.Equal(t, string(applyengine.StatusFailed), sub.Events[1].Status)
	stored, gErr := st.FindAttemptByKey(ctx, "cand_1", "k_fail")
	require.NoError(t, gErr)
	require.Equal(t, applyengine.StatusFailed, stored.Status)
	// Replaying a failed attempt returns it (no repeated side effects).
	replay, rerr := svc.Submit(ctx, applyengine.SubmitInput{
		CandidateID: "cand_1", Opportunity: opp, IdempotencyKey: "k_fail",
		Confirmed: true, Consent: true,
	})
	require.NoError(t, rerr)
	require.True(t, replay.Replayed)
	require.Equal(t, applyengine.StatusFailed, replay.Status)
}
