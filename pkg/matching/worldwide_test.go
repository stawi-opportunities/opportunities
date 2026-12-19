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
		{"US", matching.JobFacts{LocationText: "San Marino, CA"}, matching.LocationMatch},
		{"SM", matching.JobFacts{LocationText: "San Marino, CA"}, matching.LocationBlocked},
		{"SM", matching.JobFacts{LocationText: "San Marino"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Lebanon, TN"}, matching.LocationMatch},
		{"TN", matching.JobFacts{LocationText: "Lebanon, TN"}, matching.LocationBlocked},
		{"LB", matching.JobFacts{LocationText: "Remote - Lebanon, TN 37087"}, matching.LocationBlocked},
		{"US", matching.JobFacts{LocationText: "Panama City, FL"}, matching.LocationMatch},
		{"PA", matching.JobFacts{LocationText: "Panama City, FL"}, matching.LocationBlocked},
		{"PA", matching.JobFacts{LocationText: "Panama City, PA"}, matching.LocationMatch},
		{"PA", matching.JobFacts{LocationText: "Panama City, Panama"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Monrovia, CA"}, matching.LocationMatch},
		{"LR", matching.JobFacts{LocationText: "Monrovia, CA"}, matching.LocationBlocked},
		{"LR", matching.JobFacts{LocationText: "Monrovia, MO, Liberia"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Dublin, CA"}, matching.LocationMatch},
		{"IE", matching.JobFacts{LocationText: "Dublin, CA"}, matching.LocationBlocked},
		{"CA", matching.JobFacts{LocationText: "Dublin, CA"}, matching.LocationBlocked},
		{"IE", matching.JobFacts{LocationText: "Dublin"}, matching.LocationMatch},
		{"IE", matching.JobFacts{LocationText: "Dublin, Leinster, Ireland"}, matching.LocationMatch},
		{"KE", matching.JobFacts{LocationText: "Nairobi, Kenya / Lebanon, TN"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Lebanon, TN / Nairobi, Kenya"}, matching.LocationMatch},
		{"KE", matching.JobFacts{LocationText: "Lebanon, TN / Nairobi, Kenya"}, matching.LocationMatch},
		{"US", matching.JobFacts{LocationText: "Lebanon, TN - Remote, US"}, matching.LocationMatch},
		{"LB", matching.JobFacts{LocationText: "Lebanon, TN - Remote, US"}, matching.LocationBlocked},
		// A street or district named like a country.
		{"GN", matching.JobFacts{LocationText: "Guinea Street, Leeds"}, matching.LocationBlocked},
		{"GB", matching.JobFacts{LocationText: "Guinea Street, Leeds"}, matching.LocationMatch},
		{"JM", matching.JobFacts{LocationText: "Jamaica Plain, MA"}, matching.LocationBlocked},
		{"KE", matching.JobFacts{LocationText: "Mombasa Road"}, matching.LocationMatch},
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
		{"KE", "sw", true}, {"BR", "pt", false}, {"DE", "de", false},
		{"US", "de", false}, {"IN", "hi", false}, {"CM", "fr", false}, {"AE", "ar", false}, {"SA", "ar", false}, {"QA", "ar", false},
		{"KW", "ar", false}, {"EG", "ar", false}, {"KE", "de", false}, {"DE", "fr", false},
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

// Skipping the language question says nothing: postings in the main
// languages of the seeker's country stay open to them, others do not.
func TestLanguageFit_LanguagesNeverStated(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		home, lang string
		unstated   bool
		want       bool
	}{
		{"BR", "pt", true, true},
		{"PH", "tl", true, true},
		{"NO", "nb", true, true},
		{"BR", "de", true, false},
		{"", "pt", true, false},
		{"BR", "pt", false, false},
	} {
		p := &matching.SeekerProfile{HomeCountry: tc.home, Languages: []string{"en"}, LanguagesUnstated: tc.unstated}
		require.Equal(t, tc.want, matching.LanguageFit(p, matching.JobFacts{Title: "Cook", Language: tc.lang}), "%+v", tc)
	}
	p := &matching.SeekerProfile{HomeCountry: "DE", LanguagesUnstated: true}
	require.False(t, matching.LanguageFit(p, matching.JobFacts{Title: "German-Speaking Support Agent"}), "a title that asks for one needs it stated")
	require.True(t, matching.LanguageFit(&matching.SeekerProfile{Languages: []string{"no"}}, matching.JobFacts{Title: "Kokk", Language: "nb"}))
}
