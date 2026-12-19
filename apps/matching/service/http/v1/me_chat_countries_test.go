package v1

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// What the assistant filled in, as the chat turn stores it.
func settledFields(m map[string]any) onboardingChatFields {
	return applySafeDefaults(sanitizeFields(agentMapToFields(m)))
}

func TestAgentFields_SalaryTextAndCurrencyAgree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		in             map[string]any
		currency, text string
	}{
		{"figures only, home country", map[string]any{"country": "KE", "salary_min": 30000}, "KES", "KES 30000+"},
		{"figures only, country by name", map[string]any{"country": "Brazil", "salary_min": 3000, "salary_max": 4000}, "BRL", "BRL 3000–4000"},
		{"one figure", map[string]any{"country": "IN", "salary_min": 25000, "salary_max": 25000}, "INR", "INR 25000"},
		{"jobs in one other country", map[string]any{"country": "KE", "preferred_countries": []string{"DE"}, "salary_min": 2500}, "EUR", "EUR 2500+"},
		{"currency given", map[string]any{"country": "KE", "currency": "usd", "salary_min": 800}, "USD", "USD 800+"},
		{"country unknown", map[string]any{"salary_max": 900}, "USD", "USD up to 900"},
		{"own words keep their currency", map[string]any{"country": "KE", "salary_expectation": "USD 800 a month", "salary_min": 800}, "USD", "USD 800 a month"},
		{"own words, sign", map[string]any{"country": "PL", "salary_expectation": "at least €2500", "salary_min": 2500}, "EUR", "at least €2500"},
		{"own words, figure first", map[string]any{"country": "PL", "salary_expectation": "30k EUR", "salary_min": 30000}, "EUR", "30k EUR"},
		{"own words, no currency", map[string]any{"country": "PL", "salary_expectation": "6000 a month", "salary_min": 6000}, "PLN", "6000 a month"},
		{"market rate", map[string]any{"country": "PL", "currency": "MKT"}, "MKT", "market rates (open)"},
		{"no pay named", map[string]any{"country": "PL"}, "", ""},
	} {
		got := settledFields(tc.in)
		require.Equal(t, tc.currency, got.Currency, tc.name)
		require.Equal(t, tc.text, got.SalaryExpectation, tc.name)
	}
}

func TestAgentFields_AnyCountry(t *testing.T) {
	t.Parallel()
	for country, want := range map[string]struct{ code, region string }{
		"Brazil": {"BR", "South America"}, "Germany": {"DE", "Europe"}, "IN": {"IN", "Asia"}, "U.S.": {"US", "North America"},
		"Mexico": {"MX", "North America"}, "Kenya": {"KE", "Africa"}, "Nepal": {"NP", "Asia"}, "Qatar": {"QA", "Middle East"},
		"New Zealand": {"NZ", "Oceania"},
	} {
		got := settledFields(map[string]any{"country": country, "preferred_languages": []string{"Hindi", "español"}})
		require.Equal(t, want.code, got.Country, country)
		require.Equal(t, []string{want.code}, got.PreferredCountries, country)
		require.Equal(t, []string{want.region}, got.PreferredRegions, country)
		require.Equal(t, []string{"Hindi", "Spanish"}, got.PreferredLanguages, country)
	}
}
