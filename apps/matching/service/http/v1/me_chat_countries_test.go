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
		// A name several countries use is the seeker's own, when theirs is one.
		{"60000 dollars", "AU", "", "AUD"},
		{"$60000", "CA", "", "CAD"},
		{"60k bucks", "NZ", "", "NZD"},
		{"$5000", "SG", "", "SGD"},
		{"$20000", "HK", "", "HKD"},
		{"$20000 a month", "MX", "", "MXN"},
		{"$2.000.000", "CO", "", "COP"},
		{"$800000", "CL", "", "CLP"},
		{"$3000", "MX", "US", "USD"},
		{"1500 dólares", "MX", "", "USD"},
		{"$800", "LR", "", "USD"},
		{"$800", "BR", "", "USD"},
		{"5000 pesos", "CU", "", "CUP"},
		{"200000 francs", "FR", "", "EUR"},
		{"200000 francs", "RW", "", "RWF"},
		{"200000 francs", "SN", "", "XOF"},
		{"5000 francs", "DE", "CH", "CHF"},
		{"200000 francs CFA", "FR", "", "XOF"},
		{"200000 FCFA", "CM", "", "XAF"},
		{"30000 sh", "KE", "", "KES"},
		{"30000 Shs.", "UG", "DE", "UGX"},
		{"Shs 500,000", "UG", "", "UGX"},
		{"30,000/= per month", "TZ", "DE", "TZS"},
		{"30000ksh", "UG", "", "KES"},
		// A country beside the name settles it.
		{"500000 Ugandan shillings", "KE", "", "UGX"},
		{"Kenya shillings 30000", "UG", "", "KES"},
		{"30000 a month in Kenya shillings", "UG", "", "KES"},
		{"60000 New Zealand dollars", "AU", "", "NZD"},
		{"4000 Singapore dollars", "MY", "", "SGD"},
		{"2000 US dollars", "CA", "", "USD"},
		{"4000 Canadian dollars", "KE", "", "CAD"},
		{"40000 Liberian dollars", "LR", "", "LRD"},
		{"5000 Swiss francs", "FR", "", "CHF"},
		{"20k Egyptian pounds", "GB", "", "EGP"},
		{"30000 Philippine pesos", "US", "", "PHP"},
		// The name must stand by the figure.
		{"30 thousand a month in euros", "PL", "", "EUR"},
		{"euros, around 2000", "PL", "", "EUR"},
		{"thirty thousand shillings", "UG", "DE", "UGX"},
		{"I want to be paid in euros", "PL", "", "EUR"},
		{"2500 brutto euro", "PL", "", "EUR"},
		{"1.5 million UGX", "KE", "", "UGX"},
		{"25000 rs", "PK", "", "PKR"},
		{"interested in a won cause, 30000", "KE", "", "KES"},
		{"3000000 won", "KE", "", "KRW"},
		{"I won't take less than 30000", "KE", "", "KES"},
		{"30000, won't take less", "KE", "", "KES"},
		{"I have won 3 awards, 30000", "KE", "", "KES"},
		{"I can lift heavy pounds and want 30000", "KE", "", "KES"},
		{"30000 and I won prizes", "KE", "", "KES"},
		// Codes no longer in use are words.
		{"30 sit down", "KE", "", "KES"},
		{"30000 sit", "KE", "", "KES"},
		{"8000 mad", "MA", "", "MAD"},
		{"8000 mad", "KE", "", "KES"},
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
