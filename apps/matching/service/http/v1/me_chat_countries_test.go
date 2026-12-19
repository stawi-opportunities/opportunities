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

// The currency the seeker names wins over the one of their country.
func TestAgentFields_NamedCurrency(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ text, home, jobs, want string }{
		{"800 dollars", "KE", "", "USD"},
		{"usd 800", "KE", "", "USD"},
		{"800usd a month", "KE", "", "USD"},
		{"Usd. 800", "KE", "", "USD"},
		{"US$ 800", "KE", "", "USD"},
		{"$800", "KE", "", "USD"},
		{"2000 euros", "KE", "", "EUR"},
		{"2,000 eur", "KE", "", "EUR"},
		{"KSh 30000", "KE", "DE", "KES"},
		{"ksh30000", "KE", "DE", "KES"},
		{"Kshs. 30,000", "KE", "DE", "KES"},
		{"30000 shillings", "KE", "DE", "KES"},
		{"30000 shillings", "UG", "DE", "UGX"},
		{"R$ 3000", "BR", "PT", "BRL"},
		{"R$3.000", "BR", "", "BRL"},
		{"3000 reais", "BR", "PT", "BRL"},
		{"C$ 60000", "KE", "", "CAD"},
		{"CA$60k", "IN", "", "CAD"},
		{"A$ 70000", "IN", "", "AUD"},
		{"R 15000", "ZA", "GB", "ZAR"},
		{"£30k", "KE", "", "GBP"},
		{"30k pounds", "NG", "", "GBP"},
		{"Rs 25000", "IN", "", "INR"},
		{"Rs. 25000", "PK", "", "PKR"},
		{"20000 pesos", "MX", "", "MXN"},
		{"20000 pesos", "PH", "US", "PHP"},
		{"150000 naira", "NG", "GB", "NGN"},
		{"6000 zł", "PL", "DE", "PLN"},
		// No currency named, though some words look like one.
		{"30000 per month", "KE", "", "KES"},
		{"30000 all in", "KE", "", "KES"},
		{"Try 30000", "KE", "", "KES"},
		{"TRY 30000", "KE", "", "TRY"},
		{"try 30000", "KE", "", "KES"},
		{"a real 3000 net", "DE", "", "EUR"},
		{"30000 a month", "KE", "DE", "EUR"},
	} {
		in := map[string]any{"country": tc.home, "salary_expectation": tc.text, "salary_min": 1000}
		if tc.jobs != "" {
			in["preferred_countries"] = []string{tc.jobs}
		}
		require.Equal(t, tc.want, settledFields(in).Currency, "%q home %s jobs %s", tc.text, tc.home, tc.jobs)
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
