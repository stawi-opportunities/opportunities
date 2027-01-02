//go:build integration

package v1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type hireStoryHTTPEnv struct {
	ctx  context.Context
	gdb  *gorm.DB
	mux  *http.ServeMux
	auth func(http.Handler) http.Handler
}

func newHireStoryHTTPEnv(t *testing.T) *hireStoryHTTPEnv {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	store := hirestories.NewStore(func(ctx context.Context, _ bool) *gorm.DB { return gdb.WithContext(ctx) })
	deps := v1.HireStoryDeps{Store: store}
	auth := httpmw.NewCandidateAuth(nil)
	mux := http.NewServeMux()
	mux.Handle("GET /me/hire-story-consent", auth(v1.MeHireStoryConsentHandler(deps)))
	mux.Handle("PUT /me/hire-story-consent/{application_id}", auth(v1.MeHireStoryConsentHandler(deps)))
	mux.Handle("DELETE /me/hire-story-consent/{application_id}", auth(v1.MeHireStoryConsentHandler(deps)))
	mux.Handle("GET /public/hire-stories", v1.PublicHireStoriesHandler(deps))
	mux.Handle("POST /_admin/hire-stories/publish",
		httpmw.RequireAdmin(httpmw.AdminAuthConfig{AllowUnauthenticated: true}, v1.AdminPublishHireStoryHandler(deps)))
	return &hireStoryHTTPEnv{ctx: ctx, gdb: gdb, mux: mux, auth: auth}
}

func (e *hireStoryHTTPEnv) seed(t *testing.T, profileID, candidateID, name, applicationID, title, employer, verification string) {
	t.Helper()
	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	require.NoError(t, e.gdb.Create(&domain.CandidateProfile{
		BaseModel: domain.BaseModel{ID: candidateID}, ProfileID: profileID, Name: name,
		EmailDigest: "weekly", Subscription: domain.SubscriptionFree, ActiveJobLimit: 1,
	}).Error)
	stage := "hired"
	require.NoError(t, e.gdb.Create(&applications.ApplicationRecord{
		ApplicationID: applicationID, CandidateID: profileID, OpportunityID: "stawi_hire:job_" + applicationID,
		MatchID: "hire_" + applicationID, Status: string(applications.StatusAccepted),
		CurrentStage: &stage, SeekerStage: &stage, Source: string(applications.SourceStawiHire),
		SourceRef: applicationID, JobTitle: title, EmployerName: employer,
		Metadata: json.RawMessage(`{"note":"EMPLOYER_PRIVATE_MARKER"}`), CreatedAt: now, UpdatedAt: now,
	}).Error)
	require.NoError(t, e.gdb.Create(&applications.OutcomeStateRecord{
		ApplicationID: applicationID, CandidateID: profileID, Source: string(applications.SourceStawiHire),
		CurrentOutcome: string(applications.OutcomeHired), Verification: verification,
		TerminalOutcome: string(applications.OutcomeHired), TerminalAt: &now,
		LastEventID: "evt_" + applicationID, LastEventAt: now, CreatedAt: now, UpdatedAt: now,
	}).Error)
}

func (e *hireStoryHTTPEnv) do(t *testing.T, method, path, profile string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(method, path, &buf)
	if profile != "" {
		req.Header.Set("X-Profile-ID", profile)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func TestHireStoryConsentHTTPFlowAndImmediateRevocation(t *testing.T) {
	env := newHireStoryHTTPEnv(t)
	env.seed(t, "prof_amina", "cand_amina", "Amina Wanjiku", "app_amina", "Operations Supervisor", "Acme Logistics",
		string(applications.VerificationATSReported))
	env.seed(t, "prof_baraka", "cand_baraka", "Baraka Otieno", "app_baraka", "Watchman", "Gate Co",
		string(applications.VerificationATSReported))

	// Auth required for candidate routes.
	require.Equal(t, http.StatusUnauthorized, env.do(t, http.MethodGet, "/me/hire-story-consent", "", nil).Code)
	require.Equal(t, http.StatusUnauthorized, env.do(t, http.MethodPut, "/me/hire-story-consent/app_amina", "", map[string]any{
		"granted": true, "consent_version": hirestories.ConsentVersion, "display_mode": "initials", "allowed_fields": []string{"job_title"},
	}).Code)

	// GET state: only the seeker's own verified hired outcome and exact consent text.
	rec := env.do(t, http.MethodGet, "/me/hire-story-consent", "prof_amina", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.NotContains(t, rec.Body.String(), "prof_baraka")
	require.NotContains(t, rec.Body.String(), "app_baraka")
	var state v1HireStoryConsentState
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &state))
	require.Equal(t, hirestories.ConsentVersion, state.ConsentVersion)
	require.Equal(t, hirestories.ConsentText, state.ConsentText)
	require.Len(t, state.Outcomes, 1)
	require.Equal(t, "app_amina", state.Outcomes[0].ApplicationID)
	require.Nil(t, state.Outcomes[0].Consent)

	// A stale consent version is refused and records nothing.
	rec = env.do(t, http.MethodPut, "/me/hire-story-consent/app_amina", "prof_amina", map[string]any{
		"granted": true, "consent_version": "2026-01-01", "display_mode": "initials", "allowed_fields": []string{"job_title"},
	})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "consent_version_mismatch")

	// Another seeker cannot consent to or withdraw this application.
	rec = env.do(t, http.MethodPut, "/me/hire-story-consent/app_amina", "prof_baraka", map[string]any{
		"granted": true, "consent_version": hirestories.ConsentVersion, "display_mode": "initials", "allowed_fields": []string{"job_title"},
	})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	rec = env.do(t, http.MethodDelete, "/me/hire-story-consent/app_amina", "prof_baraka", nil)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	// Public page lists no stories before consent and publish.
	rec = env.do(t, http.MethodGet, "/public/hire-stories", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"stories":[]}`, rec.Body.String())

	// Explicit consent submission.
	consentBody := map[string]any{
		"granted": true, "consent_version": hirestories.ConsentVersion,
		"display_mode": "initials", "allowed_fields": []string{"job_title"},
	}
	rec = env.do(t, http.MethodPut, "/me/hire-story-consent/app_amina", "prof_amina", consentBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var consent v1HireStoryConsent
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &consent))
	require.NotEmpty(t, consent.ConsentID)
	require.Equal(t, 1, consent.Version)
	require.Equal(t, hirestories.ConsentText, consent.ConsentText)

	// Repeated identical submission is idempotent.
	rec = env.do(t, http.MethodPut, "/me/hire-story-consent/app_amina", "prof_amina", consentBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var consentAgain v1HireStoryConsent
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &consentAgain))
	require.Equal(t, consent.ConsentID, consentAgain.ConsentID)
	require.Equal(t, 1, consentAgain.Version)

	// Admin publish requires a recorded consent id.
	rec = env.do(t, http.MethodPost, "/_admin/hire-stories/publish", "", map[string]any{})
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = env.do(t, http.MethodPost, "/_admin/hire-stories/publish", "", map[string]any{"consent_id": "missing"})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	rec = env.do(t, http.MethodPost, "/_admin/hire-stories/publish", "", map[string]any{"consent_id": consent.ConsentID})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"display_name":"A. W."`)
	require.NotContains(t, rec.Body.String(), "Amina Wanjiku")

	// Public list now has the sealed story only, with no private identifiers.
	rec = env.do(t, http.MethodGet, "/public/hire-stories", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var public struct {
		Stories []hirestories.PublicStory `json:"stories"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &public))
	require.Len(t, public.Stories, 1)
	require.Equal(t, "A. W.", public.Stories[0].DisplayName)
	require.Equal(t, "Operations Supervisor", public.Stories[0].JobTitle)
	require.Empty(t, public.Stories[0].Employer, "employer was not an allowed field")
	for _, secret := range []string{"prof_amina", "cand_amina", "app_amina", "EMPLOYER_PRIVATE_MARKER", consent.ConsentID} {
		require.NotContains(t, rec.Body.String(), secret)
	}

	// Withdrawal removes the story immediately from the public list.
	rec = env.do(t, http.MethodDelete, "/me/hire-story-consent/app_amina", "prof_amina", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var withdrawn v1HireStoryConsent
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &withdrawn))
	require.NotNil(t, withdrawn.WithdrawnAt)

	rec = env.do(t, http.MethodGet, "/public/hire-stories", "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.JSONEq(t, `{"stories":[]}`, rec.Body.String())

	// Publishing the withdrawn consent is refused.
	rec = env.do(t, http.MethodPost, "/_admin/hire-stories/publish", "", map[string]any{"consent_id": consent.ConsentID})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "consent_not_active")
}

func TestHireStoryAdminPublishRouteRequiresAdmin(t *testing.T) {
	env := newHireStoryHTTPEnv(t)
	// A second mux with RequireAdmin fail-closed, as in production.
	failClosed := http.NewServeMux()
	failClosed.Handle("POST /_admin/hire-stories/publish",
		httpmw.RequireAdmin(httpmw.AdminAuthConfig{}, v1.AdminPublishHireStoryHandler(v1.HireStoryDeps{Store: hirestories.NewStore(func(ctx context.Context, _ bool) *gorm.DB {
			return env.gdb.WithContext(ctx)
		})})))
	req := httptest.NewRequest(http.MethodPost, "/_admin/hire-stories/publish", bytes.NewBufferString(`{"consent_id":"x"}`))
	rec := httptest.NewRecorder()
	failClosed.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}

type v1HireStoryConsent struct {
	ConsentID      string     `json:"consent_id"`
	Version        int        `json:"version"`
	ConsentVersion string     `json:"consent_version"`
	ConsentText    string     `json:"consent_text"`
	ConsentAt      time.Time  `json:"consent_at"`
	WithdrawnAt    *time.Time `json:"withdrawn_at"`
	DisplayMode    string     `json:"display_mode"`
	AllowedFields  []string   `json:"allowed_fields"`
	Outcome        string     `json:"outcome"`
	ApplicationID  string     `json:"application_id"`
}

type v1HireStoryConsentState struct {
	ConsentVersion string `json:"consent_version"`
	ConsentText    string `json:"consent_text"`
	Outcomes       []struct {
		ApplicationID string              `json:"application_id"`
		Consent       *v1HireStoryConsent `json:"consent"`
	} `json:"outcomes"`
}
