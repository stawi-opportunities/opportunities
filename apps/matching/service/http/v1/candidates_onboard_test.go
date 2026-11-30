package v1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/profilecontacts"
)

type fakeOnboardStore struct {
	txErr        error
	seed         *domain.CandidateProfile
	updatedCand  *domain.CandidateProfile
	draftCleared bool
}

func (f *fakeOnboardStore) OnboardAtomically(_ context.Context, profileID string, mutate func(*domain.CandidateProfile)) (string, error) {
	if f.txErr != nil {
		return "", f.txErr
	}
	// Simulate product-local candidate id distinct from platform profile_id.
	c := &domain.CandidateProfile{ProfileID: profileID}
	c.ID = "cand_" + profileID
	if f.seed != nil {
		*c = *f.seed
		c.ProfileID = profileID
		if c.ID == "" {
			c.ID = "cand_" + profileID
		}
	}
	mutate(c)
	f.updatedCand = c
	f.draftCleared = true
	return c.ID, nil
}

type fakeOnboardMatchTrigger struct {
	called      bool
	candidateID string
	kinds       []string
	err         error
}

func (f *fakeOnboardMatchTrigger) TriggerInitialMatch(_ context.Context, candidateID string, kinds []string) error {
	f.called = true
	f.candidateID = candidateID
	f.kinds = kinds
	return f.err
}

func reqOnboard(t *testing.T, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/candidates/onboard", bytes.NewBufferString(body))
	r.Header.Set("X-Candidate-ID", "cand_onboard_1")
	r.Header.Set("Content-Type", "application/json")
	return r
}

const validBody = `{
  "target_job_title": "Backend Engineer",
  "experience_level": "mid",
  "job_search_status": "actively_looking",
  "wants_ats_report": true,
  "preferred_regions": ["Africa"],
  "preferred_timezones": ["UTC+0"],
  "preferred_languages": ["English"],
  "job_types": ["Full-time"],
  "country": "KE",
  "plan": "starter",
  "agree_terms": true
}`

func TestCandidatesOnboardHandler_Success(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, validBody))

	require.Equal(t, http.StatusOK, rec.Code)
	var resp map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "cand_cand_onboard_1", resp["id"])    // product-local job-seeker id
	require.Equal(t, "cand_onboard_1", resp["profile_id"]) // platform person (JWT sub)
	require.NotNil(t, store.updatedCand)
	require.Equal(t, "Backend Engineer", store.updatedCand.TargetJobTitle)
	require.Equal(t, "mid", store.updatedCand.ExperienceLevel)
	require.Equal(t, "starter", store.updatedCand.PlanID)
	require.Equal(t, domain.CandidateActive, store.updatedCand.Status)
	require.True(t, store.draftCleared)
}

func TestCandidatesOnboardHandler_RejectsMissingRequiredFields(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))

	tests := map[string]string{
		"missing plan":      `{"target_job_title":"PM","experience_level":"mid","job_search_status":"a","country":"KE","agree_terms":true,"wants_ats_report":false,"preferred_regions":[],"preferred_timezones":[],"preferred_languages":[],"job_types":[]}`,
		"agree_terms false": `{"target_job_title":"PM","experience_level":"mid","job_search_status":"a","country":"KE","plan":"starter","agree_terms":false,"wants_ats_report":false,"preferred_regions":[],"preferred_timezones":[],"preferred_languages":[],"job_types":[]}`,
		"invalid plan":      `{"target_job_title":"PM","experience_level":"mid","job_search_status":"a","country":"KE","plan":"gold","agree_terms":true,"wants_ats_report":false,"preferred_regions":[],"preferred_timezones":[],"preferred_languages":[],"job_types":[]}`,
		"unparseable":       `not json`,
	}
	for name, body := range tests {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, reqOnboard(t, body))
		require.Equal(t, http.StatusBadRequest, rec.Code, name)
	}
	require.Nil(t, store.updatedCand, "no transaction should run for bad payloads")
}

func TestCandidatesOnboardHandler_EmptyTargetJobTitleAccepted(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{}
	trigger := &fakeOnboardMatchTrigger{}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{
		Store: store,
		Match: trigger,
	}))

	const noTitle = `{
	  "experience_level": "mid",
	  "job_search_status": "actively_looking",
	  "wants_ats_report": false,
	  "preferred_regions": [],
	  "preferred_timezones": [],
	  "preferred_languages": [],
	  "job_types": [],
	  "country": "KE",
	  "plan": "starter",
	  "agree_terms": true
	}`

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, noTitle))

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, store.updatedCand)
	require.Empty(t, store.updatedCand.TargetJobTitle)
	require.True(t, trigger.called, "initial match trigger must fire after a successful onboard")
	// Matches and the match index are keyed by the profile id, not the
	// product candidate id the store returns.
	require.Equal(t, "cand_onboard_1", trigger.candidateID)
	require.Equal(t, []string{"job"}, trigger.kinds)
}

func TestCandidatesOnboardHandler_MatchTriggerErrorIsNonFatal(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{}
	trigger := &fakeOnboardMatchTrigger{err: errors.New("emit wedged")}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{
		Store: store,
		Match: trigger,
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, validBody))

	require.Equal(t, http.StatusOK, rec.Code, "a trigger failure must not fail the onboard response")
	require.True(t, trigger.called)
}

func TestCandidatesOnboardHandler_DoesNotDowngradePaidSubscription(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{
		seed: &domain.CandidateProfile{
			Subscription: domain.SubscriptionPaid,
			PlanID:       "pro",
		},
	}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))

	// Concurrent late onboard after checkout activated — must keep paid + plan.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, validBody)) // validBody plan is starter

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, store.updatedCand)
	require.Equal(t, domain.SubscriptionPaid, store.updatedCand.Subscription)
	require.Equal(t, "pro", store.updatedCand.PlanID)
	require.Equal(t, "Backend Engineer", store.updatedCand.TargetJobTitle)
}

// Every entitled tier keeps the tier and plan it holds; only an unentitled
// candidate takes the plan picked in the wizard. The handler never sets the
// tier itself (the store does not write it either).
func TestCandidatesOnboardHandler_EntitledTiersKeepPlan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tier     domain.SubscriptionTier
		wantPlan string
	}{
		{domain.SubscriptionPaid, "managed"},
		{domain.SubscriptionTrial, "managed"},
		{domain.SubscriptionPastDue, "managed"},
		{"active", "managed"}, // legacy entitled value
		{domain.SubscriptionFree, "starter"},
		{domain.SubscriptionCancelled, "starter"},
	} {
		t.Run(string(tc.tier), func(t *testing.T) {
			t.Parallel()
			store := &fakeOnboardStore{seed: &domain.CandidateProfile{Subscription: tc.tier, PlanID: "managed"}}
			h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, reqOnboard(t, validBody)) // plan: starter
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.tier, store.updatedCand.Subscription, "tier is never rewritten")
			require.Equal(t, tc.wantPlan, store.updatedCand.PlanID)
		})
	}
}

func TestCandidatesOnboardHandler_StoreErrorReturnsProblemJSON(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{txErr: errors.New("db wedged")}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, validBody))

	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Equal(t, "application/problem+json", rec.Header().Get("Content-Type"))
	require.Contains(t, rec.Body.String(), "onboard_failed")
}

func TestCandidatesOnboardHandler_MethodOther(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/candidates/onboard", nil)
	r.Header.Set("X-Candidate-ID", "cand_x")
	h.ServeHTTP(rec, r)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

type fakeOnboardContacts struct {
	got []string
	ids []string
	err error
}

func (f *fakeOnboardContacts) EnsureDetails(_ context.Context, details []string, _ []string) ([]profilecontacts.Ref, error) {
	f.got = append(f.got, details...)
	refs := make([]profilecontacts.Ref, 0, len(f.ids))
	for _, id := range f.ids {
		refs = append(refs, profilecontacts.Ref{ID: id})
	}
	return refs, f.err
}

// A seeker without a CV picks occupations, a country and a town. The first
// occupation becomes the target title, every occupation is stored as a
// comma-separated preferred role (the form the matcher reads as titles),
// languages are comma-separated too, and the initial match opts in to jobs.
func TestCandidatesOnboardHandler_CVLessSeeker(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{}
	trigger := &fakeOnboardMatchTrigger{}
	contacts := &fakeOnboardContacts{ids: []string{"contact_1"}}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{
		Store: store, Match: trigger, Contacts: contacts,
	}))

	const body = `{
	  "target_job_title": "",
	  "job_types": ["House help", " Cook ", ""],
	  "preferred_languages": ["en", "sw"],
	  "country": "KE",
	  "town": " Kisumu ",
	  "phone": "+254 700 000000",
	  "whatsapp_alerts": true,
	  "job_search_status": "actively_looking",
	  "plan": "starter",
	  "agree_terms": true
	}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, body))

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	c := store.updatedCand
	require.NotNil(t, c)
	require.Equal(t, "House help", c.TargetJobTitle)
	require.Equal(t, "House help, Cook", c.PreferredRoles)
	require.Equal(t, "en, sw", c.Languages)
	require.Equal(t, "KE", c.PreferredCountries)
	require.Equal(t, "Kisumu", c.PreferredLocations)
	require.True(t, c.CommWhatsapp)
	require.Equal(t, []string{"+254 700 000000"}, contacts.got)
	require.Equal(t, []string{"contact_1"}, []string(c.CVContactIDs))
	require.True(t, c.OnboardingComplete(), "title + country is the onboarding minimum")
	require.Equal(t, []string{"job"}, trigger.kinds, "occupations are not opportunity kinds")
}

func TestCandidatesOnboardHandler_PhoneIsBestEffort(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		phone    string
		contacts *fakeOnboardContacts
		wantSent bool
	}{
		"profile service down": {phone: "0700000000", contacts: &fakeOnboardContacts{err: errors.New("unavailable")}, wantSent: true},
		"oversized number":     {phone: "0700000000 0700000000 0700000000 07", contacts: &fakeOnboardContacts{ids: []string{"x"}}},
		"blank number":         {phone: "  ", contacts: &fakeOnboardContacts{ids: []string{"x"}}},
		"known id kept once":   {phone: "0700000000", contacts: &fakeOnboardContacts{ids: []string{"seed_contact"}}, wantSent: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &fakeOnboardStore{seed: &domain.CandidateProfile{CVContactIDs: []string{"seed_contact"}}}
			h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{
				Store: store, Contacts: tc.contacts,
			}))
			body, err := json.Marshal(map[string]any{
				"target_job_title": "Watchman", "country": "UG", "phone": tc.phone,
				"plan": "starter", "agree_terms": true,
			})
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, reqOnboard(t, string(body)))

			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.wantSent, len(tc.contacts.got) > 0)
			require.Equal(t, []string{"seed_contact"}, []string(store.updatedCand.CVContactIDs),
				"no new contact id on failure, and a known id is not duplicated")
		})
	}
}
