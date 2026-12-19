package v1

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The answer is read the same way wherever the seeker lives.
func TestHeuristicExtract_AnyCountry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		msg, country, region, currency string
		languages                      []string
	}{
		{"I am a cook in Brazil and speak Portuguese, I want 3000 a month", "BR", "South America", "BRL", []string{"Portuguese"}},
		{"Nurse from Munich, I speak German and English, €45000", "DE", "Europe", "EUR", []string{"English", "German"}},
		{"Driver in Mumbai, Hindi and English, 25000 a month", "IN", "Asia", "INR", []string{"English", "Hindi"}},
		{"Warehouse worker in the United States, $42,000", "US", "North America", "USD", []string{"English"}},
		{"Cook in Nairobi, Swahili and English, KES 30000", "KE", "Africa", "KES", []string{"English", "Swahili"}},
		{"Guard in Nepal", "NP", "Asia", "", []string{"English"}},
	} {
		f := heuristicExtract(tc.msg)
		f.TargetJobTitle = "Cook"
		f = applySafeDefaults(f)
		require.Equal(t, tc.country, f.Country, tc.msg)
		require.Equal(t, []string{tc.country}, f.PreferredCountries, tc.msg)
		require.Equal(t, []string{tc.region}, f.PreferredRegions, tc.msg)
		require.Equal(t, tc.currency, f.Currency, tc.msg)
		require.ElementsMatch(t, tc.languages, f.PreferredLanguages, tc.msg)
	}
	// Words that only look like a place or a currency.
	const msg = "Contact us, the team makes 20000 meals in Thailand's style"
	_, _, currency := extractSalary(msg)
	require.Empty(t, currency)
	f := heuristicExtract(msg)
	require.NotContains(t, f.PreferredCountries, "US")
	require.Empty(t, f.PreferredLanguages)
}

func TestHeuristicExtract_JobsFromACountryIsNotHome(t *testing.T) {
	t.Parallel()
	for msg, want := range map[string]struct {
		home string
		jobs []string
	}{
		"Show me jobs from Germany":                                   {"", []string{"DE"}},
		"I live in Kenya and want nursing jobs in Germany or Austria": {"KE", []string{"DE", "AT"}},
		"Cook jobs in Spain, I live in Morocco":                       {"MA", []string{"ES"}},
		"I am in Lima and want to move to Canada":                     {"PE", []string{"CA"}},
		"Looking for a driver job, living in Poland":                  {"PL", []string{"PL"}},
		"I work in Brazil as a cook":                                  {"BR", []string{"BR"}},
	} {
		f := heuristicExtract(msg)
		require.Equal(t, want.home, f.Country, msg)
		require.ElementsMatch(t, want.jobs, f.PreferredCountries, msg)
	}
}

func TestHeuristicExtract_KeepsThePayPeriod(t *testing.T) {
	t.Parallel()
	for msg, want := range map[string]string{
		"I am a cook in Brazil, 3000 a month":     "BRL 3000 a month",
		"Driver in Poland, PLN 6000-8000 monthly": "PLN 6000–8000 a month",
		"Cleaner in Germany, 15 EUR an hour":      "EUR 15 an hour",
		"Cleaner in Germany, EUR 15/hour":         "EUR 15 an hour",
		"Nurse in the US, $80k per year":          "USD 80000 a year",
		"Jobs in Japan, 4000000":                  "JPY 4000000",
	} {
		require.Equal(t, want, heuristicExtract(msg).SalaryExpectation, msg)
	}
}
