package v1

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/profilecontacts"
)

// CandidatesOnboardStore is what the handler needs from the
// repository: one atomic operation that updates the candidate row
// with the submitted profile values AND clears the onboarding_draft
// in the same transaction. Implemented in production by a thin
// adapter over CandidateRepository.Transaction.
type CandidatesOnboardStore interface {
	// OnboardAtomically applies mutate to the job-seeker for profileID
	// (JWT sub) and returns the product-local candidate_id.
	OnboardAtomically(ctx context.Context, profileID string, mutate func(*domain.CandidateProfile)) (candidateID string, err error)
}

// OnboardMatchTrigger fires the candidate-change / preference-update
// path so a freshly-onboarded candidate gets gap-fill matches even
// before (or without) a CV upload. Production impl emits a
// PreferencesUpdatedV1 event onto the preferences-updated topic, which
// the PreferenceMatchHandler consumes. Best-effort: errors are logged,
// never surfaced to the onboard response.
type OnboardMatchTrigger interface {
	TriggerInitialMatch(ctx context.Context, candidateID string, kinds []string) error
}

// OnboardContacts stores a phone number the seeker typed as a standalone
// ProfileService contact and returns its id; the number itself is never
// written to candidate_profiles. *profilecontacts.Service implements it.
type OnboardContacts interface {
	EnsureDetails(ctx context.Context, details []string, knownIDs []string) ([]profilecontacts.Ref, error)
}

// CandidatesOnboardDeps bundles the inputs the handler needs.
type CandidatesOnboardDeps struct {
	Store CandidatesOnboardStore
	// Match optionally fires the initial match pass after a successful
	// onboard. nil disables the trigger (the wizard still completes).
	Match OnboardMatchTrigger
	// Contacts optionally stores the phone number. nil (or a failure)
	// drops the number; the onboarding still completes.
	Contacts OnboardContacts
}

// onboardPayload mirrors ui/app/src/api/candidates.ts:OnboardingPayload.
type onboardPayload struct {
	TargetJobTitle     string   `json:"target_job_title"`
	ExperienceLevel    string   `json:"experience_level"`
	JobSearchStatus    string   `json:"job_search_status"`
	SalaryRange        string   `json:"salary_range,omitempty"`
	WantsATSReport     bool     `json:"wants_ats_report"`
	PreferredRegions   []string `json:"preferred_regions"`
	PreferredTimezones []string `json:"preferred_timezones"`
	PreferredLanguages []string `json:"preferred_languages"`
	JobTypes           []string `json:"job_types"`
	Country            string   `json:"country"`
	Plan               string   `json:"plan"`
	AgreeTerms         bool     `json:"agree_terms"`
	SalaryMin          *float32 `json:"salary_min,omitempty"`
	SalaryMax          *float32 `json:"salary_max,omitempty"`
	USWorkAuth         *bool    `json:"us_work_auth,omitempty"`
	NeedsSponsorship   *bool    `json:"needs_sponsorship,omitempty"`
	Currency           string   `json:"currency,omitempty"`
	// Town is free text ("Kisumu"), stored in preferred_locations.
	Town string `json:"town,omitempty"`
	// Phone is optional; it goes to ProfileService contacts, never the row.
	Phone string `json:"phone,omitempty"`
	// WhatsAppAlerts opts the seeker in to match alerts on WhatsApp.
	WhatsAppAlerts bool `json:"whatsapp_alerts,omitempty"`
}

// maxOnboardPhone bounds the phone field: a number with spaces and a
// country code, not an essay.
const maxOnboardPhone = 32

func validPlan(plan string) bool {
	switch plan {
	case "starter", "pro", "managed":
		return true
	}
	return false
}

// CandidatesOnboardHandler serves POST /candidates/onboard — the
// wizard's final submit. Promotes the in-progress draft into the
// canonical candidate-profile columns AND clears the onboarding_draft
// in one transaction. It never touches the billing columns: a free
// candidate stays free until checkout activates a pass, and an entitled
// one keeps the tier and plan they paid for.
func CandidatesOnboardHandler(deps CandidatesOnboardDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed,
				"method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		// JWT sub = platform profile_id (person). Job-seeker candidate_id is separate.
		profileID := httpmw.ProfileIDFromContext(ctx)

		body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest,
				"body_read_failed", "could not read request body")
			return
		}
		var in onboardPayload
		if err := json.Unmarshal(body, &in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest,
				"invalid_json", "request body is not valid JSON")
			return
		}
		// Minimal validation — most schema enforcement lives in the
		// wizard's client-side react-hook-form Step1/2/3 schemas.
		// Server-side we guard the cross-step invariants: agree_terms
		// must be true, plan must be a known tier. target_job_title is
		// OPTIONAL — the wizard never collects a job title; matching keys
		// off the CV embedding + preferred roles/geo/salary, so an empty
		// title must be accepted.
		if !validPlan(in.Plan) {
			httpmw.ProblemJSON(w, http.StatusBadRequest,
				"invalid_plan", "plan must be one of: starter, pro, managed")
			return
		}
		if !in.AgreeTerms {
			httpmw.ProblemJSON(w, http.StatusBadRequest,
				"terms_not_accepted", "agree_terms must be true to onboard")
			return
		}

		// job_types carries occupation names ("Cook", "House help"): they
		// become extra seeker titles. A seeker who only picked occupations
		// gets the first as the target title the match vector is built from.
		jobTypes := domain.SplitList(domain.JoinList(in.JobTypes))
		title := strings.TrimSpace(in.TargetJobTitle)
		if title == "" && len(jobTypes) > 0 {
			title = jobTypes[0]
		}
		contactIDs := onboardPhoneContact(ctx, deps.Contacts, in.Phone)

		candidateID, err := deps.Store.OnboardAtomically(ctx, profileID, func(c *domain.CandidateProfile) {
			c.ProfileID = profileID
			c.TargetJobTitle = title
			c.ExperienceLevel = in.ExperienceLevel
			c.JobSearchStatus = in.JobSearchStatus
			c.WantsATSReport = in.WantsATSReport
			// Comma-separated, the form the profile hub and the matcher read
			// (candidatestore.splitCSV); JSON arrays here were read back as
			// `["Cook"` and dropped from the seeker's titles and languages.
			c.PreferredRegions = domain.JoinList(in.PreferredRegions)
			c.PreferredTimezones = domain.JoinList(in.PreferredTimezones)
			c.Languages = domain.JoinList(in.PreferredLanguages)
			c.PreferredRoles = domain.JoinList(jobTypes)
			c.PreferredCountries = strings.TrimSpace(in.Country)
			if town := strings.TrimSpace(in.Town); town != "" {
				c.PreferredLocations = town
			}
			if in.WhatsAppAlerts {
				c.CommWhatsapp = true
			}
			for _, id := range contactIDs {
				if !slices.Contains(c.CVContactIDs, id) {
					c.CVContactIDs = append(c.CVContactIDs, id)
				}
			}
			// The plan the seeker picked is what checkout will sell them. An
			// entitled candidate (paid, trial, past_due) keeps the plan and
			// tier they hold: onboarding never downgrades a purchase. The
			// store writes neither billing column (see SaveOnboarding).
			if !billing.Entitled(string(c.Subscription)) {
				c.PlanID = in.Plan
			}
			c.Status = domain.CandidateActive
			if in.SalaryMin != nil {
				c.SalaryMin = *in.SalaryMin
			}
			if in.SalaryMax != nil {
				c.SalaryMax = *in.SalaryMax
			}
			if in.USWorkAuth != nil {
				c.USWorkAuth = in.USWorkAuth
			}
			if in.NeedsSponsorship != nil {
				c.NeedsSponsorship = in.NeedsSponsorship
			}
			if in.Currency != "" {
				c.Currency = in.Currency
			}
		})
		if err != nil {
			log.WithError(err).WithField("profile_id", profileID).
				Error("candidates/onboard: transaction failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway,
				"onboard_failed", "could not save onboarding data")
			return
		}
		if candidateID == "" {
			candidateID = profileID // legacy safety
		}

		// Matches and the match index are keyed by the profile id (the
		// match key), not the product candidate id.
		if deps.Match != nil {
			// Opt in to the job kind: job_types are occupations ("Cook"), not
			// opportunity kinds, and an unknown kind opts in to nothing.
			if err := deps.Match.TriggerInitialMatch(ctx, profileID, []string{"job"}); err != nil {
				log.WithError(err).WithField("candidate_id", candidateID).
					WithField("profile_id", profileID).
					Warn("candidates/onboard: initial match trigger failed (non-fatal)")
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":         candidateID, // product-local job-seeker id
			"profile_id": profileID,   // platform person (JWT sub)
		})
	}
}

// onboardPhoneContact stores the optional phone number as a ProfileService
// contact and returns its ids. Best-effort: a missing directory, a blank or
// oversized number, or a ProfileService error returns nil.
func onboardPhoneContact(ctx context.Context, contacts OnboardContacts, phone string) []string {
	phone = strings.TrimSpace(phone)
	if contacts == nil || phone == "" || len(phone) > maxOnboardPhone {
		return nil
	}
	refs, err := contacts.EnsureDetails(ctx, []string{phone}, nil)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("candidates/onboard: phone contact not stored (non-fatal)")
	}
	return profilecontacts.IDs(refs)
}
