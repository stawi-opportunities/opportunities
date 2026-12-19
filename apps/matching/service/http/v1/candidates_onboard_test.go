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
	require.True(t, c.MatchAlerts, "the WhatsApp alerts opt-in turns match alerts on")
	require.Equal(t, []string{"+254700000000"}, contacts.got)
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

// A number is read in the country the seeker gave for the phone, or on its
// own when it is international. The country they want to work in and the one
// they are browsing from never decide it: that would store a stranger's.
func TestCandidatesOnboardHandler_PhoneOfAnyCountry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ country, phoneCountry, phone, want string }{
		{"US", "US", "(415) 555-2671", "+14155552671"},
		{"IN", "IN", "98765 43210", "+919876543210"},
		{"BR", "BR", "(11) 91234-5678", "+5511912345678"},
		{"KE", "KE", "0712 345 678", "+254712345678"},
		{"KE", "KE", "+49 171 2345678", "+491712345678"},
		// Abroad with a phone from home.
		{"DE", "KE", "0712345678", "+254712345678"},
		{"GB", "UG", "0772123456", "+256772123456"},
		{"AE", "GH", "0241234567", "+233241234567"},
		{"US", "NG", "08031234567", "+2348031234567"},
		{"DE", "DE", "254712345678", "+254712345678"},
		// The phone's country is not known: as typed.
		{"DE", "", "0712345678", "0712345678"},
		{"GB", "", "0712345678", "0712345678"},
		{"AE", "", "0712345678", "0712345678"},
		{"US", "", "0712345678", "0712345678"},
		{"", "", "0712345678", "0712345678"},
		{"AT", "", "254712345678", "254712345678"},
		{"US", "", "479 555 0123", "479 555 0123"},
		{"US", "", "(479) 555-0123", "(479) 555-0123"},
		{"CN", "", "166 7859 0784", "166 7859 0784"},
		{"BR", "", "51 99123-4567", "51 99123-4567"},
		{"IT", "", "369 654 6369", "369 654 6369"},
		{"NO", "US", "479 555 0123", "+14795550123"},
		{"DE", "", "0241234567", "0241234567"},
	} {
		contacts := &fakeOnboardContacts{ids: []string{"c1"}}
		h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{
			Store: &fakeOnboardStore{}, Contacts: contacts,
		}))
		body, err := json.Marshal(map[string]any{
			"target_job_title": "Cook", "country": tc.country, "phone": tc.phone, "phone_country": tc.phoneCountry,
			"plan": "starter", "agree_terms": true,
		})
		require.NoError(t, err)
		req := reqOnboard(t, string(body))
		req.Header.Set("CF-IPCountry", "DE")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, []string{tc.want}, contacts.got, "%+v", tc)
	}
}

// A seeker whose CV filled the profile is sent back to onboarding for the
// one answer missing (the country). Submitting it must not wipe what the CV
// and profile hub stored: blank answers keep the row's values, occupations
// and the town go in front of the stored lists, and the currency changes
// only together with a salary.
func TestCandidatesOnboardHandler_ReonboardingKeepsRicherProfile(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{seed: &domain.CandidateProfile{
		TargetJobTitle:     "Senior Accountant",
		ExperienceLevel:    "senior",
		JobSearchStatus:    "open_to_offers",
		PreferredRoles:     "Accountant, Auditor",
		PreferredRegions:   "Africa",
		PreferredTimezones: "EAT",
		Languages:          "en, fr",
		PreferredLocations: "Nairobi, Mombasa",
		SalaryMin:          100000,
		SalaryMax:          150000,
		Currency:           "KES",
		WantsATSReport:     true,
	}}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))

	// What the onboarding form sends: its answers, blanks for the rest,
	// the default USD currency without a salary.
	const body = `{
	  "target_job_title": "", "experience_level": "", "job_search_status": "",
	  "job_types": ["Cook"], "preferred_regions": [], "preferred_timezones": [],
	  "preferred_languages": [], "country": "KE", "town": "Kisumu",
	  "currency": "USD", "wants_ats_report": false, "plan": "starter", "agree_terms": true
	}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	c := store.updatedCand
	require.Equal(t, "Senior Accountant", c.TargetJobTitle, "a pick never replaces a stored title")
	require.Equal(t, "senior", c.ExperienceLevel)
	require.Equal(t, "open_to_offers", c.JobSearchStatus)
	require.Equal(t, "Cook, Accountant, Auditor", c.PreferredRoles)
	require.Equal(t, "Africa", c.PreferredRegions)
	require.Equal(t, "EAT", c.PreferredTimezones)
	require.Equal(t, "en, fr", c.Languages)
	require.Equal(t, "Kisumu, Nairobi, Mombasa", c.PreferredLocations)
	require.Equal(t, "KE", c.PreferredCountries)
	require.Equal(t, "KES", c.Currency, "no salary submitted: currency unchanged")
	require.EqualValues(t, 100000, c.SalaryMin)
	require.True(t, c.WantsATSReport)
	require.True(t, c.OnboardingComplete())
}

func TestCandidatesOnboardHandler_SubmittedAnswersReplaceAndSalarySetsCurrency(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{seed: &domain.CandidateProfile{
		TargetJobTitle: "Accountant", Languages: "en", Currency: "KES", SalaryMin: 1,
		PreferredLocations: "Kisumu, Nairobi",
	}}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))
	const body = `{"target_job_title":"Driver","preferred_languages":["en","sw"],"country":"UG",
	  "town":"kisumu","salary_min":500,"currency":"USD","plan":"starter","agree_terms":true}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, body))
	require.Equal(t, http.StatusOK, rec.Code)
	c := store.updatedCand
	require.Equal(t, "Driver", c.TargetJobTitle)
	require.Equal(t, "en, sw", c.Languages)
	require.Equal(t, "UG", c.PreferredCountries)
	require.Equal(t, "kisumu, Nairobi", c.PreferredLocations, "the town is not listed twice")
	require.EqualValues(t, 500, c.SalaryMin)
	require.Equal(t, "USD", c.Currency)
}

// Employment types are not jobs: they never become the target title.
func TestCandidatesOnboardHandler_EmploymentTypesAreNotTheJob(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))
	const body = `{"target_job_title":"Internship","job_types":["Full-time","Nurse"],"country":"KE",
	  "plan":"starter","agree_terms":true}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, body))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "Nurse", store.updatedCand.TargetJobTitle)
	require.True(t, store.updatedCand.OnboardingComplete())
}

// The simple (no-CV) path asks what fits the occupation instead of office
// fields: years doing the work, live-in for a house help, a licence and a
// motorbike for a rider. Known answers are stored in work_details (merged
// over what the row holds); unknown keys or values are dropped, never stored.
func TestCandidatesOnboardHandler_WorkDetails(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		seed      domain.WorkDetails
		body      string
		want      map[string]string
		wantYears int
	}{
		"house help answers": {
			body: `"work_details": {"years": "3to5", "live_in": "yes"}`,
			want: map[string]string{"years": "3to5", "live_in": "yes"}, wantYears: 3,
		},
		"rider answers": {
			body: `"work_details": {"years": "gt5", "driving_licence": "yes", "own_motorbike": "no"}`,
			want: map[string]string{"years": "gt5", "driving_licence": "yes", "own_motorbike": "no"}, wantYears: 6,
		},
		"under a year sets no years": {
			body: `"work_details": {"years": "lt1"}`,
			want: map[string]string{"years": "lt1"}, wantYears: 0,
		},
		"unknown keys and values are dropped": {
			body: `"work_details": {"years": "forever", "live_in": "maybe", "salary": "100", "own_motorbike": "yes"}`,
			want: map[string]string{"own_motorbike": "yes"}, wantYears: 0,
		},
		"merged over the stored answers": {
			seed: domain.WorkDetails{"live_in": "no", "years": "1to2"},
			body: `"work_details": {"years": "3to5"}`,
			want: map[string]string{"live_in": "no", "years": "3to5"}, wantYears: 3,
		},
		"none sent keeps the stored answers": {
			seed: domain.WorkDetails{"live_in": "either"},
			body: `"work_details": {}`,
			want: map[string]string{"live_in": "either"}, wantYears: 0,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &fakeOnboardStore{seed: &domain.CandidateProfile{WorkDetails: tc.seed}}
			h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))
			body := `{"job_types": ["House help"], "country": "KE", "plan": "starter", "agree_terms": true, ` + tc.body + `}`
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, reqOnboard(t, body))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			c := store.updatedCand
			require.Equal(t, domain.WorkDetails(tc.want), c.WorkDetails)
			require.Equal(t, tc.wantYears, c.YearsExperience)
		})
	}
}

// Choosing Remote, or a country, in onboarding replaces the other: a
// profile never ends up with both from a correction.
func TestCandidatesOnboardHandler_CountryAndRemoteReplaceEachOther(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		seed        domain.CandidateProfile
		body        string
		wantCountry string
		wantRegions string
	}{
		"country to remote": {
			seed: domain.CandidateProfile{PreferredCountries: "KE", PreferredRegions: "East Africa"},
			body: `"country": "", "preferred_regions": ["remote"]`, wantCountry: "", wantRegions: "remote",
		},
		"remote to a country": {
			seed: domain.CandidateProfile{PreferredRegions: "East Africa, remote"},
			body: `"country": "UG", "preferred_regions": []`, wantCountry: "UG", wantRegions: "East Africa",
		},
		"a country and remote from the chat stay together": {
			seed: domain.CandidateProfile{},
			body: `"country": "KE", "preferred_regions": ["remote"]`, wantCountry: "KE", wantRegions: "remote",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			seed := tc.seed
			store := &fakeOnboardStore{seed: &seed}
			h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))
			body := `{"job_types": ["Cook"], "plan": "starter", "agree_terms": true, ` + tc.body + `}`
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, reqOnboard(t, body))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tc.wantCountry, store.updatedCand.PreferredCountries)
			require.Equal(t, tc.wantRegions, store.updatedCand.PreferredRegions)
		})
	}
}

// A years answer never lowers what the CV showed.
func TestCandidatesOnboardHandler_YearsNeverGoDown(t *testing.T) {
	t.Parallel()
	store := &fakeOnboardStore{seed: &domain.CandidateProfile{YearsExperience: 10}}
	h := httpmw.NewCandidateAuth(nil)(v1.CandidatesOnboardHandler(v1.CandidatesOnboardDeps{Store: store}))
	body := `{"job_types": ["Cook"], "country": "KE", "plan": "starter", "agree_terms": true, "work_details": {"years": "3to5"}}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqOnboard(t, body))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 10, store.updatedCand.YearsExperience)
	require.Equal(t, "3to5", store.updatedCand.WorkDetails["years"])
}
