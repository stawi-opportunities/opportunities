package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/preferences"
)

// PreferenceStore reads and writes the signed-in person's preferences on
// their own profile. *preferences.Store implements it.
type PreferenceStore interface {
	Get(ctx context.Context, profileID string) (preferences.Prefs, error)
	Set(ctx context.Context, profileID string, p preferences.Prefs) (preferences.Prefs, error)
}

// currencyOption is one currency the caller's country may pay in.
// Display is the monthly plan in it ("KES 1,300", "US$10").
type currencyOption struct {
	Currency string   `json:"currency"`
	Methods  []string `json:"methods"`
	Display  string   `json:"display"`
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
}

// mePreferencesInput is the PUT body. An absent field keeps its value;
// "" clears it.
type mePreferencesInput struct {
	PreferredCurrency *string `json:"preferred_currency"`
	PreferredLanguage *string `json:"preferred_language"`
}

func currencyOptionsFor(country string) []currencyOption {
	prices := billing.OfferedCurrencies(country)
	out := make([]currencyOption, len(prices))
	for i, p := range prices {
		out[i] = currencyOption{Currency: p.Currency, Methods: p.AdvertisedMethods(), Display: billing.FormatPrice(p.AmountMinor, p.Currency)}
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
	}
}

// MePreferencesHandler serves GET and PUT /me/preferences (auth'd): the
// caller's preferred payment currency and message language, kept on their
// own platform profile. The currencies offered are those of the request's
// country (CF-IPCountry); a currency the country is not offered is
// refused (400 currency_not_offered).
func MePreferencesHandler(store PreferenceStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		country := EdgeCountry(r)
		if store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "preferences_unavailable", "preferences are not available right now")
			return
		}
		switch r.Method {
		case http.MethodGet:
			current, err := store.Get(ctx, profileID)
			if err != nil {
				preferencesFailed(ctx, w, err)
				return
			}
			writePreferences(w, preferencesOf(current, country))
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
			next, ok := validatePreferences(w, in, country)
			if !ok {
				return
			}
			if in.PreferredCurrency == nil || in.PreferredLanguage == nil {
				current, err := store.Get(ctx, profileID)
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
			saved, err := store.Set(ctx, profileID, next)
			if err != nil {
				preferencesFailed(ctx, w, err)
				return
			}
			writePreferences(w, preferencesOf(saved, country))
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
