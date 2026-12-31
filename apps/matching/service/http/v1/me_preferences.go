package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/preferences"
)

// PreferenceStore reads and writes the signed-in person's preferences on
// their own profile. *preferences.Store implements it.
type PreferenceStore interface {
	Get(ctx context.Context, profileID string) (preferences.Prefs, error)
	Set(ctx context.Context, profileID string, p preferences.Prefs) (preferences.Prefs, error)
}

// ActiveJobPrefsStore reads and writes the candidate's discovery settings
// kept on candidate_profiles. *matching.Store implements it.
type ActiveJobPrefsStore interface {
	ActiveJobLimit(ctx context.Context, candidateID string) (int, error)
	SetActiveJobLimit(ctx context.Context, candidateID string, limit int) error
	ActiveJobsCount(ctx context.Context, candidateID string) (int, error)
	PendingRecommendation(ctx context.Context, candidateID string) (*matching.CandidateRecommendationRecord, error)
}

// MePreferencesDeps bundles the collaborators for GET/PUT /me/preferences.
type MePreferencesDeps struct {
	// Store is the platform-profile preferences store (currency, language).
	Store PreferenceStore
	// ActiveJobs reads and writes active_job_limit and the active job count
	// on candidate_profiles.
	ActiveJobs ActiveJobPrefsStore
	// MaxActiveJobLimit is the server cap (ACTIVE_JOB_LIMIT_MAX); <=0 uses
	// matching.DefaultActiveJobLimitMax.
	MaxActiveJobLimit int
}

// currencyOption is one currency the caller's country may pay in.
// Display is the monthly plan in it ("KES 1,429", "US$11").
type currencyOption struct {
	Currency string   `json:"currency"`
	Methods  []string `json:"methods"`
}

type pendingRecommendationDTO struct {
	OpportunityID string    `json:"opportunity_id"`
	MatchID       string    `json:"match_id,omitempty"`
	OfferedAt     time.Time `json:"offered_at"`
}

// mePreferences mirrors ui/app/src/api/preferences.ts MePreferences.
// PreferredCurrency may be one the request's country is not offered (set
// elsewhere): it is kept, and pricing ignores it there.
type mePreferences struct {
	PreferredCurrency string                 `json:"preferred_currency"`
	PreferredLanguage string                 `json:"preferred_language"`
	Country           string                 `json:"country"`
	CurrencyOptions   []currencyOption       `json:"currency_options"`
	LanguageOptions   []preferences.Language `json:"language_options"`
	// MessagesLanguage is the language messages are written in today.
	MessagesLanguage string `json:"messages_language"`
	// ActiveJobLimit is how many jobs the candidate may actively pursue.
	ActiveJobLimit int `json:"active_job_limit"`
	// MaxActiveJobLimit is the server cap for validation and the settings UI.
	MaxActiveJobLimit int `json:"max_active_job_limit"`
	// ActiveJobsInUse counts saved and non-terminal applied jobs on open listings.
	ActiveJobsInUse int `json:"active_jobs_in_use"`
	// PendingRecommendation is the one job awaiting the candidate's decision.
	PendingRecommendation *pendingRecommendationDTO `json:"pending_recommendation,omitempty"`
}

// mePreferencesInput is the PUT body. An absent field keeps its value;
// "" clears currency/language.
type mePreferencesInput struct {
	PreferredCurrency *string `json:"preferred_currency"`
	PreferredLanguage *string `json:"preferred_language"`
	ActiveJobLimit    *int    `json:"active_job_limit"`
}

func currencyOptionsFor(country string) []currencyOption {
	currencies := billing.OfferedCurrencies(country)
	out := make([]currencyOption, len(currencies))
	for i, c := range currencies {
		out[i] = currencyOption{Currency: c, Methods: billing.MethodsFor(c)}
	}
	return out
}

func preferencesOf(p preferences.Prefs, country string) mePreferences {
	return mePreferences{
		PreferredCurrency: p.Currency,
		PreferredLanguage: p.Language,
		Country:           country,
		CurrencyOptions:   currencyOptionsFor(country),
		LanguageOptions:   preferences.SupportedLanguages(),
		MessagesLanguage:  preferences.DefaultLanguage,
		ActiveJobLimit:    matching.DefaultActiveJobLimit,
		MaxActiveJobLimit: matching.DefaultActiveJobLimitMax,
	}
}

// MePreferencesHandler serves GET and PUT /me/preferences (auth'd) with the
// default server cap. Prefer MePreferencesHandlerWithDeps in production.
func MePreferencesHandler(store PreferenceStore) http.HandlerFunc {
	return MePreferencesHandlerWithDeps(MePreferencesDeps{
		Store:             store,
		MaxActiveJobLimit: matching.DefaultActiveJobLimitMax,
	})
}

// MePreferencesHandlerWithDeps serves GET and PUT /me/preferences (auth'd):
// the caller's preferred payment currency and message language, kept on their
// own platform profile, plus active_job_limit and active-job slot usage kept
// on candidate_profiles. The currencies offered are those of the request's
// country (CF-IPCountry); a currency the country is not offered is refused
// (400 currency_not_offered). An absent field on PUT keeps its value.
func MePreferencesHandlerWithDeps(deps MePreferencesDeps) http.HandlerFunc {
	maxLimit := matching.NormalizeActiveJobLimitMax(deps.MaxActiveJobLimit)
	if deps.MaxActiveJobLimit <= 0 {
		maxLimit = matching.DefaultActiveJobLimitMax
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		country := EdgeCountry(r)
		if deps.Store == nil && deps.ActiveJobs == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "preferences_unavailable", "preferences are not available right now")
			return
		}
		switch r.Method {
		case http.MethodGet:
			current := preferences.Prefs{}
			if deps.Store != nil {
				p, err := deps.Store.Get(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				current = p
			}
			out := preferencesOf(current, country)
			out.MaxActiveJobLimit = maxLimit
			if deps.ActiveJobs != nil {
				limit, err := deps.ActiveJobs.ActiveJobLimit(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				count, err := deps.ActiveJobs.ActiveJobsCount(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				pending, err := deps.ActiveJobs.PendingRecommendation(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				out.ActiveJobLimit = limit
				out.ActiveJobsInUse = count
				if pending != nil && pending.OpportunityID != "" {
					out.PendingRecommendation = &pendingRecommendationDTO{
						OpportunityID: pending.OpportunityID,
						MatchID:       pending.MatchID,
						OfferedAt:     pending.OfferedAt,
					}
				}
			}
			writePreferences(w, out)
		case http.MethodPut:
			body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024))
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
				return
			}
			var in mePreferencesInput
			if err := json.Unmarshal(body, &in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			if in.ActiveJobLimit != nil {
				if *in.ActiveJobLimit < matching.MinActiveJobLimit || *in.ActiveJobLimit > maxLimit {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "active_job_limit_out_of_range",
						fmt.Sprintf("active_job_limit must be between %d and %d", matching.MinActiveJobLimit, maxLimit))
					return
				}
			}
			next, ok := validatePreferences(w, in, country)
			if !ok {
				return
			}
			if deps.Store == nil && (in.PreferredCurrency != nil || in.PreferredLanguage != nil) {
				httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "preferences_unavailable", "preferences are not available right now")
				return
			}
			if in.ActiveJobLimit != nil && deps.ActiveJobs == nil {
				httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "preferences_unavailable", "active job limit is not available right now")
				return
			}
			if deps.Store != nil && (in.PreferredCurrency == nil || in.PreferredLanguage == nil) {
				current, err := deps.Store.Get(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				if in.PreferredCurrency == nil {
					next.Currency = current.Currency
				}
				if in.PreferredLanguage == nil {
					next.Language = current.Language
				}
			}
			saved := preferences.Prefs{}
			if deps.Store != nil {
				p, err := deps.Store.Set(ctx, profileID, next)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				saved = p
			}
			if in.ActiveJobLimit != nil {
				if err := deps.ActiveJobs.SetActiveJobLimit(ctx, profileID, *in.ActiveJobLimit); err != nil {
					if errors.Is(err, matching.ErrNotFound) {
						httpmw.ProblemJSON(w, http.StatusNotFound, "profile_not_found", "candidate profile not found")
						return
					}
					preferencesFailed(ctx, w, err)
					return
				}
			}
			out := preferencesOf(saved, country)
			out.MaxActiveJobLimit = maxLimit
			if deps.ActiveJobs != nil {
				limit, err := deps.ActiveJobs.ActiveJobLimit(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				count, err := deps.ActiveJobs.ActiveJobsCount(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				pending, err := deps.ActiveJobs.PendingRecommendation(ctx, profileID)
				if err != nil {
					preferencesFailed(ctx, w, err)
					return
				}
				out.ActiveJobLimit = limit
				out.ActiveJobsInUse = count
				if pending != nil && pending.OpportunityID != "" {
					out.PendingRecommendation = &pendingRecommendationDTO{
						OpportunityID: pending.OpportunityID,
						MatchID:       pending.MatchID,
						OfferedAt:     pending.OfferedAt,
					}
				}
			}
			writePreferences(w, out)
		default:
			w.Header().Set("Allow", "GET, PUT")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PUT")
		}
	}
}

// validatePreferences checks the named fields: a currency the request's
// country is offered (or ""), a supported language (or "").
func validatePreferences(w http.ResponseWriter, in mePreferencesInput, country string) (preferences.Prefs, bool) {
	var next preferences.Prefs
	if in.PreferredCurrency != nil {
		next.Currency = preferences.NormalizeCurrency(*in.PreferredCurrency)
		if next.Currency != "" && !billing.CurrencyOffered(country, next.Currency) {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "currency_not_offered",
				"choose one of the currencies offered where you are")
			return preferences.Prefs{}, false
		}
	}
	if in.PreferredLanguage != nil {
		lang, err := preferences.NormalizeLanguage(*in.PreferredLanguage)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "language_not_supported", "choose one of the languages listed")
			return preferences.Prefs{}, false
		}
		next.Language = lang
	}
	return next, true
}

func preferencesFailed(ctx context.Context, w http.ResponseWriter, err error) {
	if errors.Is(err, preferences.ErrForbidden) {
		httpmw.ProblemJSON(w, http.StatusForbidden, "forbidden", "only your own preferences")
		return
	}
	util.Log(ctx).WithError(err).Warn("me/preferences: profile read/write failed")
	httpmw.ProblemJSON(w, http.StatusBadGateway, "preferences_unavailable", "could not load your preferences; try again shortly")
}

func writePreferences(w http.ResponseWriter, p mePreferences) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(p)
}
