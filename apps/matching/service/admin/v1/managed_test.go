package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

const managedTestSecret = "managed-test-secret-0123456789abcdef"

type fakeManagedWorkbench struct {
	queueRes    applications.ManagedQueueResult
	queueParams applications.ManagedQueueParams
	queueErr    error

	appInput applications.StaffApplicationInput
	appRes   applications.StaffApplicationResult
	appErr   error

	outcomeInput applications.StaffOutcomeInput
	outcomeRes   applications.StaffOutcomeResult
	outcomeErr   error
}

func (f *fakeManagedWorkbench) ListQueue(_ context.Context, p applications.ManagedQueueParams) (applications.ManagedQueueResult, error) {
	f.queueParams = p
	return f.queueRes, f.queueErr
}

func (f *fakeManagedWorkbench) RecordStaffApplication(_ context.Context, in applications.StaffApplicationInput) (applications.StaffApplicationResult, error) {
	f.appInput = in
	return f.appRes, f.appErr
}

func (f *fakeManagedWorkbench) RecordStaffOutcome(_ context.Context, in applications.StaffOutcomeInput) (applications.StaffOutcomeResult, error) {
	f.outcomeInput = in
	return f.outcomeRes, f.outcomeErr
}

func adminClaims(profileID string) *security.AuthenticationClaims {
	c := &security.AuthenticationClaims{
		ProfileID: profileID,
	}
	c.Roles = []string{"admin"}
	return c
}

func withAdminClaims(req *http.Request, profileID string) *http.Request {
	c := adminClaims(profileID).ClaimsToContext(req.Context())
	return req.WithContext(c)
}

func TestManagedQueueHandlerAuthorizationAndFiltering(t *testing.T) {
	f := &fakeManagedWorkbench{queueRes: applications.ManagedQueueResult{
		Items: []applications.ManagedSubscriber{{
			CandidateID: "prof_1", DisplayName: "Amina",
			Plan:          applications.ManagedPlanState{ID: "managed", Status: "paid"},
			SLAAgeSeconds: 3600, SLATargetSeconds: 86400, Status: "needs_fulfilment",
		}},
		Filter: "needs_fulfilment", Count: 1,
	}}
	h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{SharedSecret: managedTestSecret},
		ManagedQueueHandler(ManagedAdminDeps{Workbench: f}))

	// No credentials -> 401.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_admin/managed/queue", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// Wrong secret -> 403.
	req := httptest.NewRequest(http.MethodGet, "/_admin/managed/queue", nil)
	req.Header.Set("X-Admin-Token", "wrong-secret-0123456789abcdef")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// Admin JWT claims and query params are passed through.
	req = withAdminClaims(httptest.NewRequest(http.MethodGet, "/_admin/managed/queue?status=fulfilled&limit=10&offset=2", nil), "staff_1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, applications.ManagedQueueParams{Status: "fulfilled", Limit: 10, Offset: 2}, f.queueParams)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.Contains(t, rec.Body.String(), "prof_1")
	require.NotContains(t, rec.Body.String(), "email")

	// Bad query values are rejected before the store.
	for _, target := range []string{"/_admin/managed/queue?limit=0", "/_admin/managed/queue?limit=x", "/_admin/managed/queue?offset=-1"} {
		req = withAdminClaims(httptest.NewRequest(http.MethodGet, target, nil), "staff_1")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, target)
	}

	// Store errors map to problem responses.
	f.queueErr = applications.ErrInvalidManagedQueue
	req = withAdminClaims(httptest.NewRequest(http.MethodGet, "/_admin/managed/queue", nil), "staff_1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	f.queueErr = context.DeadlineExceeded
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadGateway, rec.Code)

	// Nil workbench fails closed with unavailable.
	rec = httptest.NewRecorder()
	ManagedQueueHandler(ManagedAdminDeps{})(rec, withAdminClaims(httptest.NewRequest(http.MethodGet, "/_admin/managed/queue", nil), "staff_1"))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestManagedRecordApplicationRequiresVerifiedStaffActor(t *testing.T) {
	f := &fakeManagedWorkbench{appRes: applications.StaffApplicationResult{
		ApplicationID: "app_1", OpportunityID: "opp_1", CandidateID: "prof_1", Created: true,
		RecordedBy: applications.ManagedActor{Type: "staff", ID: "staff_1", RecordedAt: time.Now().UTC()},
	}}
	h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{SharedSecret: managedTestSecret},
		ManagedRecordApplicationHandler(ManagedAdminDeps{Workbench: f}))

	// Shared secret authenticates the route but is not a staff identity.
	req := httptest.NewRequest(http.MethodPost, "/_admin/managed/subscribers/prof_1/applications", strings.NewReader(`{"job_title":"Cook"}`))
	req.SetPathValue("candidate_id", "prof_1")
	req.Header.Set("X-Admin-Token", managedTestSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "staff_actor_required")

	// Admin JWT with profile id records the actor staff id and idempotency key.
	req = withAdminClaims(httptest.NewRequest(http.MethodPost, "/_admin/managed/subscribers/prof_1/applications",
		strings.NewReader(`{"job_title":"Cook","employer_name":"Kitchen","channel":"online"}`)), "staff_1")
	req.SetPathValue("candidate_id", "prof_1")
	req.Header.Set("Idempotency-Key", "idem-header")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)
	require.Equal(t, "prof_1", f.appInput.CandidateKey)
	require.Equal(t, "staff_1", f.appInput.ActorID)
	require.Equal(t, "idem-header", f.appInput.IdempotencyKey)
	require.Equal(t, "Cook", f.appInput.JobTitle)
	require.Equal(t, applications.ChannelOnline, f.appInput.Channel)
	require.Contains(t, rec.Body.String(), `"application_id":"app_1"`)

	// Existing pair returns 200, not 201.
	f.appRes.Created = false
	req = withAdminClaims(httptest.NewRequest(http.MethodPost, "/_admin/managed/subscribers/prof_1/applications",
		strings.NewReader(`{"job_title":"Cook"}`)), "staff_1")
	req.SetPathValue("candidate_id", "prof_1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Validation and backend errors map correctly.
	for _, tc := range []struct {
		name   string
		body   string
		err    error
		status int
	}{
		{"bad json", `{`, nil, http.StatusBadRequest},
		{"bad applied_at", `{"job_title":"Cook","applied_at":"yesterday"}`, nil, http.StatusBadRequest},
		{"invalid input", `{"job_title":"Cook"}`, applications.ErrInvalidManagedInput, http.StatusBadRequest},
		{"missing candidate", `{"job_title":"Cook"}`, applications.ErrNotFound, http.StatusNotFound},
		{"not managed", `{"job_title":"Cook"}`, applications.ErrNotManaged, http.StatusConflict},
		{"store down", `{"job_title":"Cook"}`, context.DeadlineExceeded, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.appErr = tc.err
			req := withAdminClaims(httptest.NewRequest(http.MethodPost, "/_admin/managed/subscribers/prof_1/applications",
				strings.NewReader(tc.body)), "staff_1")
			req.SetPathValue("candidate_id", "prof_1")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code)
		})
	}
}

func TestManagedRecordOutcomeHandler(t *testing.T) {
	f := &fakeManagedWorkbench{outcomeRes: applications.StaffOutcomeResult{
		ApplicationID: "app_1", CandidateID: "prof_1", Stage: "interview",
		Outcome: "interview", Verification: "candidate_reported", Updated: true, Recorded: true,
		RecordedBy: applications.ManagedActor{Type: "staff", ID: "staff_1", RecordedAt: time.Now().UTC()},
	}}
	h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{SharedSecret: managedTestSecret},
		ManagedRecordOutcomeHandler(ManagedAdminDeps{Workbench: f}))

	req := httptest.NewRequest(http.MethodPost, "/_admin/managed/subscribers/prof_1/applications/app_1/outcomes",
		strings.NewReader(`{"stage":"interview"}`))
	req.SetPathValue("candidate_id", "prof_1")
	req.SetPathValue("application_id", "app_1")
	req.Header.Set("X-Admin-Token", managedTestSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code, "secret alone is not a staff actor")

	req = withAdminClaims(httptest.NewRequest(http.MethodPost, "/_admin/managed/subscribers/prof_1/applications/app_1/outcomes",
		strings.NewReader(`{"outcome":"interview"}`)), "staff_1")
	req.SetPathValue("candidate_id", "prof_1")
	req.SetPathValue("application_id", "app_1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "prof_1", f.outcomeInput.CandidateKey)
	require.Equal(t, "app_1", f.outcomeInput.ApplicationID)
	require.Equal(t, "staff_1", f.outcomeInput.ActorID)
	require.Equal(t, applications.SeekerInterview, f.outcomeInput.Stage)
	var got applications.StaffOutcomeResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "interview", got.Outcome)
	require.NotContains(t, rec.Body.String(), "email")

	// Invalid input maps to 400; missing app to 404; non-managed to 409.
	for _, tc := range []struct {
		name   string
		body   string
		err    error
		status int
	}{
		{"bad stage", `{"stage":"nonsense"}`, applications.ErrInvalidManagedInput, http.StatusBadRequest},
		{"missing app", `{"stage":"interview"}`, applications.ErrNotFound, http.StatusNotFound},
		{"not managed", `{"stage":"interview"}`, applications.ErrNotManaged, http.StatusConflict},
		{"failure", `{"stage":"interview"}`, context.DeadlineExceeded, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.outcomeErr = tc.err
			req := withAdminClaims(httptest.NewRequest(http.MethodPost, "/_admin/managed/subscribers/prof_1/applications/app_1/outcomes",
				strings.NewReader(tc.body)), "staff_1")
			req.SetPathValue("candidate_id", "prof_1")
			req.SetPathValue("application_id", "app_1")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code)
		})
	}
}
