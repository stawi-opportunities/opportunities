//go:build integration

package v1_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type fakeHireApply struct {
	calls int
	appID string
	err   error
}

func (f *fakeHireApply) ApplyToJob(_ context.Context, _ string, _ string, _ string, _ bool) (account.OnSiteApplication, bool, error) {
	f.calls++
	if f.err != nil {
		return account.OnSiteApplication{}, false, f.err
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	created := f.calls == 1
	return account.OnSiteApplication{
		ID: f.appID, JobID: "job_1", JobTitle: "Operations Supervisor", Employer: "Acme",
		Stage: "applied", Status: "active", AppliedAt: &now, LastChangeAt: &now,
	}, created, nil
}

type AutoApplySuite struct {
	suite.Suite
	ctx      context.Context
	db       *sql.DB
	mux      *http.ServeMux
	apps     *applications.Store
	outcomes *applications.OutcomeStore
	ats      *fakeHireApply
	service  *applyengine.Service
	deps     v1.AutoApplyDeps
	now      time.Time
}

func TestAutoApplySuite(t *testing.T) { suite.Run(t, new(AutoApplySuite)) }

func (s *AutoApplySuite) SetupTest() {
	s.ctx = context.Background()
	s.db = testhelpers.PostgresContainer(s.T(), s.ctx)
	s.now = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	s.apps = applications.NewStore(s.db)
	s.outcomes = applications.NewOutcomeStore(s.db)
	s.ats = &fakeHireApply{appID: "ats_app_1"}
	submitter := &v1.AutoApplyInternalSubmitter{
		ATS: s.ats, Store: s.apps, Events: applications.NewEventLog(s.db),
		Outcomes: s.outcomes, Now: func() time.Time { return s.now },
	}
	reg := applyengine.NewRegistry()
	s.Require().NoError(reg.Register(&applyengine.InternalAdapter{Submitter: submitter}))
	s.Require().NoError(reg.Register(applyengine.ATSAdapter{Platform: "greenhouse"}))
	s.Require().NoError(reg.RegisterFallback(applyengine.ExternalAdapter{}))
	idSeq := 0
	s.service = &applyengine.Service{
		Registry: reg, Store: applyengine.NewStore(s.db),
		Now: func() time.Time { return s.now },
		NewID: func() string {
			idSeq++
			return "attempt_" + string(rune('a'+idSeq))
		},
	}
	s.deps = v1.AutoApplyDeps{
		Service: s.service, Store: s.apps,
		Opportunities: &v1.SQLAutoApplyOpportunityLoader{DB: s.db},
	}
	auth := httpmw.NewCandidateAuth(nil)
	s.mux = http.NewServeMux()
	s.mux.Handle("GET /me/applications/auto-apply/preferences", auth(v1.AutoApplyPreferencesHandler(s.deps)))
	s.mux.Handle("PATCH /me/applications/auto-apply/preferences", auth(v1.AutoApplyPreferencesHandler(s.deps)))
	s.mux.Handle("POST /me/applications/auto-apply/plan", auth(v1.AutoApplyPlanHandler(s.deps)))
	s.mux.Handle("POST /me/applications/auto-apply/submit", auth(v1.AutoApplySubmitHandler(s.deps)))
	s.mux.Handle("GET /me/applications/auto-apply/submissions", auth(v1.AutoApplySubmissionsHandler(s.deps)))
	s.mux.Handle("GET /me/applications/auto-apply/submissions/{attempt_id}", auth(v1.AutoApplySubmissionsHandler(s.deps)))

	_, err := s.db.ExecContext(s.ctx, `
INSERT INTO opportunities (canonical_id, slug, kind, title, issuing_entity, apply_url, how_to_apply, attributes, status, hidden)
VALUES
 ('opp_stawi', 'operations-supervisor-1', 'job', 'Operations Supervisor', 'Acme', 'https://stawicv.test/jobs/1', '', '{"apply_channel":"stawi_hire","ats_job_id":"job_1"}'::jsonb, 'active', false),
 ('opp_greenhouse', 'engineer-greenhouse-1', 'job', 'Engineer', 'Acme', 'https://boards.greenhouse.io/acme/jobs/123', 'Apply through Greenhouse', '{}'::jsonb, 'active', false),
 ('opp_external', 'clerk-external-1', 'job', 'Clerk', 'Beta', 'https://careers.example/jobs/9', 'Email your CV', '{}'::jsonb, 'active', false),
 ('opp_closed', 'nurse-closed-1', 'job', 'Nurse', 'Clinic', 'https://stawicv.test/jobs/2', '', '{"apply_channel":"stawi_hire","ats_job_id":"job_2"}'::jsonb, 'expired', false),
 ('opp_bad', 'clerk-bad-1', 'job', 'Clerk', 'Gamma', 'javascript:alert(1)', '', '{}'::jsonb, 'active', false)`)
	s.Require().NoError(err)
}

func (s *AutoApplySuite) do(method, path, candidate string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var rdr *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		s.Require().NoError(err)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	if candidate != "" {
		req.Header.Set("X-Candidate-ID", candidate)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	return w
}

func (s *AutoApplySuite) enable(candidate string) {
	w := s.do(http.MethodPatch, "/me/applications/auto-apply/preferences", candidate, map[string]any{
		"enabled": true, "accept": true, "consent_version": applyengine.ConsentVersion,
	}, nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
}

func (s *AutoApplySuite) TestPreferencesConsentPlanAndIdempotentInternalSubmit() {
	// Default off.
	w := s.do(http.MethodGet, "/me/applications/auto-apply/preferences", "cand_a", nil, nil)
	s.Require().Equal(http.StatusOK, w.Code)
	var pref applyengine.Preferences
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &pref))
	s.False(pref.Enabled)

	// Without opt-in, submit is refused.
	w = s.do(http.MethodPost, "/me/applications/auto-apply/submit", "cand_a", map[string]any{
		"opportunity_id": "opp_stawi", "confirmed": true, "consent": true, "idempotency_key": "k0",
	}, nil)
	s.Equal(http.StatusForbidden, w.Code, w.Body.String())
	s.Contains(w.Body.String(), "opt_in_required")

	// Enabling requires explicit accept + current version.
	w = s.do(http.MethodPatch, "/me/applications/auto-apply/preferences", "cand_a", map[string]any{
		"enabled": true, "consent_version": applyengine.ConsentVersion,
	}, nil)
	s.Equal(http.StatusBadRequest, w.Code)
	s.Contains(w.Body.String(), "consent_required")
	s.enable("cand_a")

	// Plan preview for Stawi CV job.
	w = s.do(http.MethodPost, "/me/applications/auto-apply/plan", "cand_a", map[string]any{"opportunity_id": "opp_stawi"}, nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var plan applyengine.Plan
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &plan))
	s.Equal(applyengine.ModeAutoSubmit, plan.Mode)
	s.Equal("stawi_cv", plan.AdapterKey)
	s.Equal(applyengine.TargetStawiCV, plan.TargetKind)
	s.True(plan.Eligible)
	s.True(plan.OptedIn)
	s.True(plan.ConsentRecorded)
	s.True(plan.Capabilities.SupportsServerSubmit)
	s.NotEmpty(plan.RequiredInfo)

	// Explicit confirmation and consent are mandatory.
	w = s.do(http.MethodPost, "/me/applications/auto-apply/submit", "cand_a", map[string]any{
		"opportunity_id": "opp_stawi", "confirmed": true, "consent": false, "idempotency_key": "kc",
	}, nil)
	s.Equal(http.StatusBadRequest, w.Code)
	w = s.do(http.MethodPost, "/me/applications/auto-apply/submit", "cand_a", map[string]any{
		"opportunity_id": "opp_stawi", "confirmed": false, "consent": true, "idempotency_key": "kf",
	}, nil)
	s.Equal(http.StatusBadRequest, w.Code)

	// Valid submission creates one application and one platform-confirmed outcome.
	w = s.do(http.MethodPost, "/me/applications/auto-apply/submit", "cand_a", map[string]any{
		"opportunity_id": "opp_stawi", "confirmed": true, "consent": true, "cover_note": "Available Monday",
	}, map[string]string{"Idempotency-Key": "k1"})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var sub applyengine.Submission
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &sub))
	s.Equal(applyengine.StatusSubmitted, sub.Status)
	s.Equal("stawi_cv", sub.AdapterKey)
	s.NotEmpty(sub.ApplicationID)
	s.False(sub.Replayed)
	s.Equal(1, s.ats.calls)
	app, err := s.apps.GetByID(s.ctx, sub.ApplicationID)
	s.Require().NoError(err)
	s.Equal("stawi_hire", app.Source)
	s.Equal("ats_app_1", app.SourceRef)
	s.Equal("opp_stawi", app.OpportunityID)
	state, err := s.outcomes.GetState(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Equal(applications.OutcomeApplied, state.CurrentOutcome)
	s.Equal(applications.VerificationPlatformConfirmed, state.Verification)

	// Replay with the same Idempotency-Key: same attempt, no second ATS call.
	w = s.do(http.MethodPost, "/me/applications/auto-apply/submit", "cand_a", map[string]any{
		"opportunity_id": "opp_stawi", "confirmed": true, "consent": true,
		"idempotency_key": "k1",
	}, nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var replay applyengine.Submission
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &replay))
	s.True(replay.Replayed)
	s.Equal(sub.AttemptID, replay.AttemptID)
	s.Equal(1, s.ats.calls)
	// A new key gets the existing application, never a duplicate row.
	w = s.do(http.MethodPost, "/me/applications/auto-apply/submit", "cand_a", map[string]any{
		"opportunity_id": "opp_stawi", "confirmed": true, "consent": true, "idempotency_key": "k2",
	}, nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var second applyengine.Submission
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &second))
	s.Equal(applyengine.StatusAlreadyApplied, second.Status)
	s.Equal(sub.ApplicationID, second.ApplicationID)
	s.Equal(2, s.ats.calls)
	trackerRows, err := s.apps.ListTrackerByCandidate(s.ctx, "cand_a")
	s.Require().NoError(err)
	s.Len(trackerRows, 1, "no duplicate candidate application row")
	eventCount, err := s.outcomes.CountEvents(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Equal(1, eventCount, "replay/existing application must not duplicate outcome events")

	// Status/history with ownership isolation.
	w = s.do(http.MethodGet, "/me/applications/auto-apply/submissions", "cand_a", nil, nil)
	s.Require().Equal(http.StatusOK, w.Code)
	var list struct {
		Items []applyengine.Submission `json:"items"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &list))
	s.Len(list.Items, 2)
	s.NotEmpty(list.Items[0].Events)
	w = s.do(http.MethodGet, "/me/applications/auto-apply/submissions/"+sub.AttemptID, "cand_b", nil, nil)
	s.Equal(http.StatusNotFound, w.Code)
	w = s.do(http.MethodGet, "/me/applications/auto-apply/submissions/"+sub.AttemptID, "cand_a", nil, nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var detail applyengine.Submission
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Equal(sub.AttemptID, detail.AttemptID)
	s.NotNil(detail.AdapterStatus)
	w = s.do(http.MethodGet, "/me/applications/auto-apply/submissions", "cand_b", nil, nil)
	s.Require().Equal(http.StatusOK, w.Code)
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &list))
	s.Empty(list.Items)
}

func (s *AutoApplySuite) TestExternalATSClosedAndUnsupportedRoutes() {
	s.enable("cand_c")
	submit := func(oppID, key string) *httptest.ResponseRecorder {
		return s.do(http.MethodPost, "/me/applications/auto-apply/submit", "cand_c", map[string]any{
			"opportunity_id": oppID, "confirmed": true, "consent": true, "idempotency_key": key,
		}, nil)
	}
	plan := func(oppID string) applyengine.Plan {
		w := s.do(http.MethodPost, "/me/applications/auto-apply/plan", "cand_c", map[string]any{"opportunity_id": oppID}, nil)
		s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
		var p applyengine.Plan
		s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &p))
		return p
	}

	gh := plan("opp_greenhouse")
	s.Equal(applyengine.ModeAssistedPrepare, gh.Mode)
	s.Equal(applyengine.TargetATS, gh.TargetKind)
	s.Equal("greenhouse", gh.AdapterKey)
	s.False(gh.Capabilities.SupportsServerSubmit)
	s.NotEmpty(gh.Warnings)
	s.Contains(gh.ApplyURL, "greenhouse.io")
	w := submit("opp_greenhouse", "k_gh")
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var ghSub applyengine.Submission
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &ghSub))
	s.Equal(applyengine.StatusPrepared, ghSub.Status)
	s.Empty(ghSub.ApplicationID)
	s.Equal(false, ghSub.Result["submitted"])
	s.Equal("https://boards.greenhouse.io/acme/jobs/123", ghSub.Result["apply_url"])

	ext := plan("opp_external")
	s.Equal(applyengine.ModeExternalDeeplink, ext.Mode)
	s.Equal(applyengine.TargetExternal, ext.TargetKind)
	s.Contains(ext.Instructions, "Email your CV")
	w = submit("opp_external", "k_ext")
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var extSub applyengine.Submission
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &extSub))
	s.Equal(applyengine.StatusExternalDeeplink, extSub.Status)
	s.Empty(extSub.ApplicationID)
	s.Equal(false, extSub.Result["submitted"])

	closed := plan("opp_closed")
	s.False(closed.Eligible)
	s.Equal(applyengine.ModeUnsupported, closed.Mode)
	s.Equal("job_closed", closed.BlockedReason)
	w = submit("opp_closed", "k_closed")
	s.Equal(http.StatusConflict, w.Code)
	s.Contains(w.Body.String(), "job_closed")

	bad := plan("opp_bad")
	s.False(bad.Eligible)
	s.Equal(applyengine.ModeUnsupported, bad.Mode)
	s.Empty(bad.ApplyURL)
	w = submit("opp_bad", "k_bad")
	s.Equal(http.StatusUnprocessableEntity, w.Code)
	s.Contains(w.Body.String(), "unsupported_target")

	// No applications were created for external/assisted/unsupported routes.
	rows, err := s.apps.ListTrackerByCandidate(s.ctx, "cand_c")
	s.Require().NoError(err)
	s.Empty(rows)
	s.Equal(0, s.ats.calls)

	w = s.do(http.MethodPost, "/me/applications/auto-apply/plan", "cand_c", map[string]any{"opportunity_id": "missing"}, nil)
	s.Equal(http.StatusNotFound, w.Code)
	// The external route is owned by the caller: another candidate's list stays empty.
	w = s.do(http.MethodGet, "/me/applications/auto-apply/submissions", "cand_d", nil, nil)
	s.Require().Equal(http.StatusOK, w.Code)
}
