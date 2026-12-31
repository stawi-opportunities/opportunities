package applyengine_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
)

type fakeInternal struct {
	calls []applyengine.InternalApplyRequest
	res   applyengine.InternalApplyResult
	err   error
}

func (f *fakeInternal) ApplyInternal(_ context.Context, req applyengine.InternalApplyRequest) (applyengine.InternalApplyResult, error) {
	f.calls = append(f.calls, req)
	if f.err != nil {
		return applyengine.InternalApplyResult{}, f.err
	}
	return f.res, nil
}

func registryWith(t *testing.T, internal applyengine.InternalSubmitter) *applyengine.Registry {
	t.Helper()
	reg := applyengine.NewRegistry()
	require.NoError(t, reg.Register(&applyengine.InternalAdapter{Submitter: internal}))
	require.NoError(t, reg.Register(applyengine.ATSAdapter{Platform: "greenhouse"}))
	require.NoError(t, reg.Register(applyengine.ATSAdapter{Platform: "lever"}))
	require.NoError(t, reg.RegisterFallback(applyengine.ExternalAdapter{}))
	return reg
}

func TestRegistryDetectionAndPlanModes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	internal := &fakeInternal{}
	reg := registryWith(t, internal)
	require.Len(t, reg.Capabilities(), 4)
	candidate := applyengine.CandidateInfo{
		Name: "Amina", CurrentTitle: "Operations Supervisor", Summary: "Warehouse operations",
		Skills: []string{"Logistics", "Excel"},
	}

	cases := []struct {
		name     string
		opp      applyengine.Opportunity
		adapter  string
		kind     applyengine.TargetKind
		mode     applyengine.Mode
		applyURL string
		eligible bool
		warning  string
	}{
		{
			name: "stawi hire job",
			opp: applyengine.Opportunity{ID: "opp_1", Title: "Supervisor", Employer: "Acme",
				ApplyChannel: "stawi_hire", Source: "stawi_hire", ATSJobID: "job_1", ApplyURL: "https://stawicv.test/jobs/x"},
			adapter: "stawi_cv", kind: applyengine.TargetStawiCV, mode: applyengine.ModeAutoSubmit,
			applyURL: "https://stawicv.test/jobs/x", eligible: true,
		},
		{
			name:    "free post",
			opp:     applyengine.Opportunity{ID: "opp_2", Title: "Cook", ApplyChannel: "stawi_post", ATSJobID: "job_2"},
			adapter: "stawi_cv", kind: applyengine.TargetStawiCV, mode: applyengine.ModeAutoSubmit, eligible: true,
		},
		{
			name:    "greenhouse via apply url",
			opp:     applyengine.Opportunity{ID: "opp_3", Title: "Engineer", ApplyURL: "https://boards.greenhouse.io/acme/jobs/123"},
			adapter: "greenhouse", kind: applyengine.TargetATS, mode: applyengine.ModeAssistedPrepare,
			applyURL: "https://boards.greenhouse.io/acme/jobs/123", eligible: true, warning: "does not submit",
		},
		{
			name: "ats from enrichment method",
			opp: applyengine.Opportunity{ID: "opp_4", Title: "Engineer", ApplyURL: "https://jobs.example/1",
				Attributes: map[string]any{"destination_method": "ats:lever"}},
			adapter: "lever", kind: applyengine.TargetATS, mode: applyengine.ModeAssistedPrepare,
			applyURL: "https://jobs.example/1", eligible: true, warning: "does not submit",
		},
		{
			name: "generic external",
			opp: applyengine.Opportunity{ID: "opp_5", Title: "Clerk", ApplyURL: "https://careers.example/jobs/9",
				HowToApply: "Email CV to hr@example.test"},
			adapter: "external", kind: applyengine.TargetExternal, mode: applyengine.ModeExternalDeeplink,
			applyURL: "https://careers.example/jobs/9", eligible: true, warning: "does not submit",
		},
		{
			name:    "external without url",
			opp:     applyengine.Opportunity{ID: "opp_6", Title: "Clerk", ApplyURL: "javascript:alert(1)"},
			adapter: "external", kind: applyengine.TargetExternal, mode: applyengine.ModeUnsupported, eligible: false,
		},
		{
			name:    "closed job",
			opp:     applyengine.Opportunity{ID: "opp_7", Title: "Nurse", ApplyChannel: "stawi_hire", Closed: true},
			adapter: "stawi_cv", kind: applyengine.TargetStawiCV, mode: applyengine.ModeUnsupported, eligible: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Method-only ATS detection: our fake Adapter Matches checks attributes.
			adapter, target, err := reg.Resolve(tc.opp, now)
			require.NoError(t, err)
			require.NotNil(t, adapter)
			require.Equal(t, tc.adapter, target.AdapterKey)
			require.Equal(t, tc.kind, target.Kind)
			plan, err := adapter.Plan(ctx, applyengine.PlanRequest{
				CandidateID: "cand_1", Opportunity: tc.opp, Target: target, Candidate: candidate,
				Preferences: applyengine.Preferences{Enabled: true, ConsentVersion: applyengine.ConsentVersion},
				Now:         now,
			})
			require.NoError(t, err)
			require.Equal(t, tc.mode, plan.Mode)
			require.Equal(t, tc.eligible, plan.Eligible)
			require.Equal(t, tc.applyURL, plan.ApplyURL)
			require.Equal(t, "Amina", plan.Pack.Name)
			require.Contains(t, plan.Pack.Skills, "Logistics")
			if tc.warning != "" {
				require.NotEmpty(t, plan.Warnings)
			}
			if !tc.eligible && tc.name == "external without url" {
				require.Equal(t, "no_apply_url", plan.BlockedReason)
			}
			if tc.name == "closed job" {
				require.Equal(t, "job_closed", plan.BlockedReason)
				require.NotEmpty(t, plan.Warnings)
			}
		})
	}
}

func TestPlanShowsMissingItemsAndCapabilities(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	reg := registryWith(t, &fakeInternal{})
	opp := applyengine.Opportunity{ID: "opp_1", Title: "Cook", ApplyChannel: "stawi_post", ATSJobID: "job_1"}
	adapter, target, err := reg.Resolve(opp, now)
	require.NoError(t, err)
	plan, err := adapter.Plan(ctx, applyengine.PlanRequest{
		CandidateID: "cand_1", Opportunity: opp, Target: target,
		Candidate: applyengine.CandidateInfo{}, Now: now,
	})
	require.NoError(t, err)
	require.False(t, plan.OptedIn)
	require.True(t, plan.Capabilities.SupportsServerSubmit)
	require.True(t, plan.ConsentRequired)
	require.True(t, plan.ConfirmationRequired)
	require.False(t, plan.Capabilities.ThirdPartyCredentials)
	require.False(t, plan.Capabilities.BrowserAutomation)
	require.Contains(t, plan.Missing, "Your name")
	require.Contains(t, plan.Missing, "Current or target job title")
	require.Contains(t, plan.Missing, "CV summary or skills")
	require.Equal(t, applyengine.ConsentVersion, plan.ConsentVersion)
	require.NotEmpty(t, plan.RequiredInfo)
	require.NotEmpty(t, plan.RequiredDocuments)
}

func TestExternalAndATSAdaptersNeverClaimSubmission(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	cand := applyengine.CandidateInfo{Name: "Amina", Summary: "Cook"}
	for _, adapter := range []applyengine.Adapter{
		applyengine.ExternalAdapter{},
		applyengine.ATSAdapter{Platform: "greenhouse"},
	} {
		opp := applyengine.Opportunity{ID: "o1", Title: "Cook", ApplyURL: "https://careers.example/jobs/1"}
		target := applyengine.Target{OpportunityID: "o1", JobID: "o1", ApplyURL: opp.ApplyURL}
		res, err := adapter.Submit(ctx, applyengine.SubmitRequest{
			CandidateID: "c1", Opportunity: opp, Target: target, Candidate: cand,
			Consent: true, Confirmed: true, Now: now,
		})
		require.NoError(t, err)
		require.False(t, res.Submitted)
		require.False(t, res.Created)
		require.Empty(t, res.ApplicationID)
		require.NotEmpty(t, res.ApplyURL)
		require.NotEmpty(t, res.Warnings)
		require.NotEqual(t, applyengine.StatusSubmitted, res.Status)
		require.Contains(t, res.Message, "not submit")
	}
}

func TestInternalAdapterSubmitsThroughContract(t *testing.T) {
	ctx := context.Background()
	fake := &fakeInternal{res: applyengine.InternalApplyResult{ApplicationID: "app_1", Created: true, Status: "active", Stage: "applied"}}
	adapter := &applyengine.InternalAdapter{Submitter: fake}
	opp := applyengine.Opportunity{ID: "opp_1", Title: "Cook", Employer: "Kitchen", ApplyChannel: "stawi_hire", ATSJobID: "job_1"}
	target := applyengine.Target{OpportunityID: "opp_1", JobID: "job_1", Title: "Cook", Employer: "Kitchen"}
	res, err := adapter.Submit(ctx, applyengine.SubmitRequest{
		CandidateID: "c1", Opportunity: opp, Target: target,
		CoverNote: "Available Monday", Consent: true, Confirmed: true, IdempotencyKey: "idem_1",
	})
	require.NoError(t, err)
	require.True(t, res.Submitted)
	require.True(t, res.Created)
	require.Equal(t, "app_1", res.ApplicationID)
	require.Equal(t, applyengine.StatusSubmitted, res.Status)
	require.Len(t, fake.calls, 1)
	require.Equal(t, "idem_1", fake.calls[0].IdempotencyKey)
	require.Equal(t, "Available Monday", fake.calls[0].CoverNote)

	// A repeated contract answer is honest: already applied, still linked.
	fake.res = applyengine.InternalApplyResult{ApplicationID: "app_1", Created: false}
	res, err = adapter.Submit(ctx, applyengine.SubmitRequest{
		CandidateID: "c1", Opportunity: opp, Target: target, Consent: true, Confirmed: true, IdempotencyKey: "idem_2",
	})
	require.NoError(t, err)
	require.True(t, res.Submitted)
	require.False(t, res.Created)
	require.Equal(t, applyengine.StatusAlreadyApplied, res.Status)

	// Closed targets are refused.
	target.Closed = true
	_, err = adapter.Submit(ctx, applyengine.SubmitRequest{CandidateID: "c1", Opportunity: opp, Target: target})
	require.ErrorIs(t, err, applyengine.ErrJobClosed)

	// Nil submitter is honestly unconfigured (assisted only).
	noSubmit := &applyengine.InternalAdapter{}
	require.False(t, noSubmit.Capabilities(opp).SupportsServerSubmit)
	_, err = noSubmit.Submit(ctx, applyengine.SubmitRequest{CandidateID: "c1", Opportunity: opp, Target: target})
	require.ErrorIs(t, err, applyengine.ErrNotConfigured)
}
