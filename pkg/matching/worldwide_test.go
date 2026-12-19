package matching_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// The same rules hold for a seeker in any country: jobs at home fit, jobs
// on-site abroad and remote jobs for residents of somewhere else do not.
func TestLocationFit_SeekersEverywhere(t *testing.T) {
	seeker := func(cc string) *matching.SeekerProfile {
		return &matching.SeekerProfile{Titles: []string{"Cook"}, HomeCountry: cc, AcceptCountries: []string{cc}}
	}
	cases := []struct {
		home string
		job  matching.JobFacts
		want string
	}{
		{"US", matching.JobFacts{LocationText: "San Diego, CA"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Albuquerque, New Mexico"}, matching.LocationMatch},
		{"US", matching.JobFacts{Remote: true, LocationText: "US Only"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Nairobi, Kenya"}, matching.LocationBlocked},
		{"CA", matching.JobFacts{LocationText: "San Diego, CA"}, matching.LocationBlocked},
		{"IN", matching.JobFacts{LocationText: "Pune, IN"}, matching.LocationMatch},
		{"IN", matching.JobFacts{Remote: true, LocationText: "APAC"}, matching.LocationMatch},
		{"IN", matching.JobFacts{Remote: true, LocationText: "Europe"}, matching.LocationBlocked},
		{"BR", matching.JobFacts{LocationText: "São Paulo, Brazil"}, matching.LocationMatch},
		{"BR", matching.JobFacts{Remote: true, LocationText: "Latin America"}, matching.LocationMatch},
		{"DE", matching.JobFacts{LocationText: "Leonberg, DE"}, matching.LocationMatch},
		{"DE", matching.JobFacts{Remote: true, LocationText: "EMEA"}, matching.LocationMatch},
		{"DE", matching.JobFacts{Country: "DE", LocationText: "Headquarter"}, matching.LocationMatch},
		{"NP", matching.JobFacts{LocationText: "Kathmandu, Nepal"}, matching.LocationMatch},
		{"PG", matching.JobFacts{LocationText: "Port Moresby, Papua New Guinea"}, matching.LocationMatch},
		// Towns of the United States named like a country.
		{"US", matching.JobFacts{LocationText: "Lebanon, PA"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Lebanon, PA 17042"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Cuba, Missouri, USA"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Jamaica", Country: "US"}, matching.LocationMatch},
		{"LB", matching.JobFacts{LocationText: "Lebanon, PA"}, matching.LocationBlocked},
		{"CU", matching.JobFacts{LocationText: "Cuba, MO"}, matching.LocationBlocked},
		{"JM", matching.JobFacts{LocationText: "Jamaica, NY"}, matching.LocationBlocked},
		{"JM", matching.JobFacts{LocationText: "Jamaica", Country: "US"}, matching.LocationBlocked},
		{"MX", matching.JobFacts{LocationText: "Mexico, MO"}, matching.LocationBlocked},
		{"JM", matching.JobFacts{LocationText: "Jamaica"}, matching.LocationMatch},
		{"LB", matching.JobFacts{LocationText: "Beirut, Lebanon"}, matching.LocationMatch},
		{"PA", matching.JobFacts{LocationText: "Panama, PA"}, matching.LocationMatch},
		{"MA", matching.JobFacts{LocationText: "Morocco, MA"}, matching.LocationMatch},
		// "Europe" in a listing does not reach Russia or Belarus.
		{"RU", matching.JobFacts{Remote: true, LocationText: "Europe"}, matching.LocationBlocked},
		{"BY", matching.JobFacts{Remote: true, LocationText: "EMEA"}, matching.LocationBlocked},
		{"MD", matching.JobFacts{Remote: true, LocationText: "Europe"}, matching.LocationMatch},
		{"GN", matching.JobFacts{LocationText: "Port Moresby, Papua New Guinea"}, matching.LocationBlocked},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, matching.LocationFit(seeker(tc.home), tc.job), "%s: %+v", tc.home, tc.job)
	}
}

// A listing that names its country is at home for a seeker there, in every
// country, and its name is one a person reads.
func TestLocationFit_EveryCountryByName(t *testing.T) {
	skip := map[string]bool{"GE": true, "JE": true, "JO": true} // also a US state, New Jersey and a first name
	for _, cc := range locale.ValidCountryCodes() {
		require.NotEmpty(t, matching.CountryName(cc), cc)
		if skip[cc] || locale.RegionOf(cc) == locale.RegionUnknown {
			continue
		}
		p := &matching.SeekerProfile{Titles: []string{"Cook"}, HomeCountry: cc, AcceptCountries: []string{cc}}
		job := matching.JobFacts{LocationText: matching.CountryName(cc)}
		assert.Equal(t, matching.LocationMatch, matching.LocationFit(p, job), "%s (%s)", cc, job.LocationText)
	}
}

func TestLanguageFit_HomeLanguageNeedNotBeListed(t *testing.T) {
	for _, tc := range []struct {
		home, lang string
		want       bool
	}{
		{"BR", "pt", true}, {"DE", "de", true}, {"MX", "es", true}, {"KE", "sw", true},
		{"US", "de", false}, {"IN", "hi", false}, {"CM", "fr", false}, {"AE", "ar", false}, {"SA", "ar", false}, {"QA", "ar", false},
		{"KW", "ar", false}, {"EG", "ar", true}, {"KE", "de", false}, {"DE", "fr", false},
	} {
		p := &matching.SeekerProfile{Titles: []string{"Cook"}, HomeCountry: tc.home, Languages: []string{"en"}}
		require.Equal(t, tc.want, matching.LanguageFit(p, matching.JobFacts{Title: "Cook", Language: tc.lang}), "%s %s", tc.home, tc.lang)
	}
}

// A home language never answers for a title that asks for a language.
func TestLanguageFit_TitleAsksForALanguage(t *testing.T) {
	title := matching.JobFacts{Title: "German-Speaking Support Agent"}
	p := &matching.SeekerProfile{Titles: []string{"Support Agent"}, HomeCountry: "DE"}
	require.False(t, matching.LanguageFit(p, title))
	p.Languages = []string{"en", "de"}
	require.True(t, matching.LanguageFit(p, title))
	p = &matching.SeekerProfile{HomeCountry: "AE", Languages: []string{"en"}}
	require.False(t, matching.LanguageFit(p, matching.JobFacts{Title: "Arabic Customer Service"}))
}
