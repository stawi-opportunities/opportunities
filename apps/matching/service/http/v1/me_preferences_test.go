package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/preferences"
)

type memPrefs struct {
	prefs   map[string]preferences.Prefs
	sets    int
	getErr  error
	setErr  error
	lastSet preferences.Prefs
}

func (m *memPrefs) Get(_ context.Context, profileID string) (preferences.Prefs, error) {
	if m.getErr != nil {
		return preferences.Prefs{}, m.getErr
	}
	return m.prefs[profileID], nil
}

func (m *memPrefs) Set(_ context.Context, profileID string, p preferences.Prefs) (preferences.Prefs, error) {
	if m.setErr != nil {
		return preferences.Prefs{}, m.setErr
	}
	m.sets++
	m.lastSet = p
	m.prefs[profileID] = p
	return p, nil
}

func (m *memPrefs) PreferredCurrency(ctx context.Context, profileID string) string {
	p, err := m.Get(ctx, profileID)
	if err != nil {
		return ""
	}
	return p.Currency
}

type prefsBody struct {
	PreferredCurrency string `json:"preferred_currency"`
	PreferredLanguage string `json:"preferred_language"`
	Country           string `json:"country"`
	CurrencyOptions   []struct {
		Currency string   `json:"currency"`
		Methods  []string `json:"methods"`
		Display  string   `json:"display"`
	} `json:"currency_options"`
	LanguageOptions  []preferences.Language `json:"language_options"`
	MessagesLanguage string                 `json:"messages_language"`
}

func prefsReq(t *testing.T, h http.Handler, method, country, body string) (*httptest.ResponseRecorder, prefsBody) {
	t.Helper()
	req := candReq(t, method, "/me/preferences", "prof_1", body)
	req.Header.Set("CF-IPCountry", country)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out prefsBody
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec, out
}

func currencies(b prefsBody) []string {
	var out []string
	for _, o := range b.CurrencyOptions {
		out = append(out, o.Currency)
	}
	return out
}

func TestMePreferences_GetOffersTheRequestCountrysCurrencies(t *testing.T) {
	t.Parallel()
	cases := []struct {
		country     string
		want        []string
		wantMethods [][]string
	}{
		{"KE", []string{"KES", "USD"}, [][]string{{"mobile_money"}, {"card"}}},
		// Nigeria's mobile money is live-only, so the page names no method
		// for NGN; card is in USD (the card rail charges USD only).
		{"NG", []string{"NGN", "USD"}, [][]string{{}, {"card"}}},
		{"US", []string{"USD"}, [][]string{{"card"}}},
	}
	for _, tc := range cases {
		store := &memPrefs{prefs: map[string]preferences.Prefs{"prof_1": {Currency: "KES", Language: "sw"}}}
		h := httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandler(store))
		rec, got := prefsReq(t, h, http.MethodGet, tc.country, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, tc.want, currencies(got), tc.country)
		for i, o := range got.CurrencyOptions {
			require.Equal(t, tc.wantMethods[i], o.Methods, "%s %s methods", tc.country, o.Currency)
		}
		require.Equal(t, "KES", got.PreferredCurrency, "kept even where not offered")
		require.Equal(t, "sw", got.PreferredLanguage)
		require.Equal(t, "en", got.MessagesLanguage)
		require.Len(t, got.LanguageOptions, 10)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	}
}

func TestMePreferences_PutValidates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, country, body string
		start               preferences.Prefs
		wantStatus          int
		wantProblem         string
		want                preferences.Prefs
	}{
		{"Kenyan picks USD", "KE", `{"preferred_currency":"usd","preferred_language":"sw"}`, preferences.Prefs{}, 200, "", preferences.Prefs{Currency: "USD", Language: "sw"}},
		{"US visitor cannot pick KES", "US", `{"preferred_currency":"KES"}`, preferences.Prefs{}, 400, "currency_not_offered", preferences.Prefs{}},
		{"Nigerian picks USD for card", "NG", `{"preferred_currency":"USD"}`, preferences.Prefs{}, 200, "", preferences.Prefs{Currency: "USD"}},
		{"Nigerian cannot pick KES", "NG", `{"preferred_currency":"KES"}`, preferences.Prefs{}, 400, "currency_not_offered", preferences.Prefs{}},
		{"unsupported language", "KE", `{"preferred_language":"de"}`, preferences.Prefs{}, 400, "language_not_supported", preferences.Prefs{}},
		{"empty clears", "US", `{"preferred_currency":"","preferred_language":""}`, preferences.Prefs{Currency: "KES", Language: "sw"}, 200, "", preferences.Prefs{}},
		{"absent field keeps its value", "US", `{"preferred_language":"fr"}`, preferences.Prefs{Currency: "KES", Language: "sw"}, 200, "", preferences.Prefs{Currency: "KES", Language: "fr"}},
		{"region tag canonicalised", "KE", `{"preferred_language":"sw-KE"}`, preferences.Prefs{}, 200, "", preferences.Prefs{Language: "sw"}},
		{"bad JSON", "KE", `{`, preferences.Prefs{}, 400, "invalid_json", preferences.Prefs{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &memPrefs{prefs: map[string]preferences.Prefs{"prof_1": tc.start}}
			h := httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandler(store))
			rec, got := prefsReq(t, h, http.MethodPut, tc.country, tc.body)
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			if tc.wantProblem != "" {
				require.Contains(t, rec.Body.String(), tc.wantProblem)
				require.Zero(t, store.sets, "nothing written")
				return
			}
			require.Equal(t, tc.want, store.lastSet)
			require.Equal(t, tc.want.Currency, got.PreferredCurrency)
			require.Equal(t, tc.want.Language, got.PreferredLanguage)
		})
	}
}

func TestMePreferences_ProfileFailures(t *testing.T) {
	t.Parallel()
	store := &memPrefs{prefs: map[string]preferences.Prefs{}, getErr: errors.New("down")}
	h := httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandler(store))
	rec, _ := prefsReq(t, h, http.MethodGet, "KE", "")
	require.Equal(t, http.StatusBadGateway, rec.Code)

	store = &memPrefs{prefs: map[string]preferences.Prefs{}, setErr: preferences.ErrForbidden}
	h = httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandler(store))
	rec, _ = prefsReq(t, h, http.MethodPut, "KE", `{"preferred_currency":"KES","preferred_language":"en"}`)
	require.Equal(t, http.StatusForbidden, rec.Code)

	h = httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandler(nil))
	rec, _ = prefsReq(t, h, http.MethodGet, "KE", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	h = httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandler(&memPrefs{prefs: map[string]preferences.Prefs{}}))
	rec, _ = prefsReq(t, h, http.MethodDelete, "KE", "")
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	req := httptest.NewRequest(http.MethodGet, "/me/preferences", strings.NewReader(""))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code, "signed-in only")
}

// A checkout that names no currency defaults to the caller's preferred
// currency where their country is offered it; an explicit currency wins;
// a failed preference read falls back to the country default.
func TestCheckoutHandler_PreferredCurrencyDefault(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, country, body string
		pref                preferences.Prefs
		prefErr             error
		wantCurrency        string
	}{
		{"Kenyan prefers USD", "KE", `{"plan_id":"starter"}`, preferences.Prefs{Currency: "USD"}, nil, "USD"},
		{"US visitor prefers KES: USD default", "US", `{"plan_id":"starter"}`, preferences.Prefs{Currency: "KES"}, nil, "USD"},
		{"explicit currency wins", "KE", `{"plan_id":"starter","currency":"KES"}`, preferences.Prefs{Currency: "USD"}, nil, "KES"},
		{"profile read fails: country default", "KE", `{"plan_id":"starter"}`, preferences.Prefs{}, errors.New("down"), "KES"},
		{"no preference", "KE", `{"plan_id":"starter"}`, preferences.Prefs{}, nil, "KES"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gw := &stubGateway{}
			prefs := &memPrefs{prefs: map[string]preferences.Prefs{"cand_1": tc.pref}, getErr: tc.prefErr}
			h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw, Preferences: prefs,
				Phones: phonesOf{"+254700000001"}, MobileMoney: everywhereMobileMoney}))
			req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", tc.body)
			req.Header.Set("CF-IPCountry", tc.country)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tc.wantCurrency, gw.lastReq.Currency)
			require.Equal(t, tc.country, gw.lastReq.Country)
		})
	}

	// An explicit currency the country is not offered is still refused,
	// whatever the preference.
	gw := &stubGateway{}
	prefs := &memPrefs{prefs: map[string]preferences.Prefs{"cand_1": {Currency: "USD"}}}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw, Preferences: prefs}))
	req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"starter","currency":"KES"}`)
	req.Header.Set("CF-IPCountry", "US")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "currency_not_offered")
}

// The plans of a signed-in caller default to their preferred currency
// where it is offered, and mark it; anonymous callers are unchanged.
func TestPlansHandler_MarksThePreferredCurrency(t *testing.T) {
	t.Parallel()
	prefs := &memPrefs{prefs: map[string]preferences.Prefs{"prof_usd": {Currency: "USD"}, "prof_kes": {Currency: "KES"}}}
	h := httpmw.OptionalCandidateAuth(nil)(v1.PlansHandler(v1.PlansDeps{Preferences: prefs,
		Phones: phonesOf{"+254700000001"}, MobileMoney: everywhereMobileMoney}))
	type price struct {
		Currency  string `json:"currency"`
		Preferred bool   `json:"preferred"`
	}
	type body struct {
		Currency          string `json:"currency"`
		PreferredCurrency string `json:"preferred_currency"`
		Plans             []struct {
			Price  price   `json:"price"`
			Prices []price `json:"prices"`
		} `json:"plans"`
	}
	cases := []struct {
		name, profile, country      string
		wantCurrency, wantPreferred string
		wantPrices                  []price
	}{
		{"anonymous Kenyan", "", "KE", "KES", "", []price{{"KES", false}, {"USD", false}}},
		{"Kenyan prefers USD", "prof_usd", "KE", "USD", "USD", []price{{"KES", false}, {"USD", true}}},
		{"Kenyan prefers KES", "prof_kes", "KE", "KES", "KES", []price{{"KES", true}, {"USD", false}}},
		{"US visitor prefers KES", "prof_kes", "US", "USD", "", []price{{"USD", false}}},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
		req.Header.Set("CF-IPCountry", tc.country)
		if tc.profile != "" {
			req.Header.Set("X-Profile-ID", tc.profile)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, tc.name)
		require.Contains(t, rec.Header().Get("Vary"), "Authorization", "priced per caller")
		var got body
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Equal(t, tc.wantCurrency, got.Currency, tc.name)
		require.Equal(t, tc.wantPreferred, got.PreferredCurrency, tc.name)
		require.Equal(t, tc.wantCurrency, got.Plans[0].Price.Currency, tc.name)
		require.Equal(t, tc.wantPrices, got.Plans[0].Prices, tc.name)
	}
}
