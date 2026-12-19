package locale

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHomeLanguages_EveryCountry(t *testing.T) {
	cases := map[string][]string{
		"BR": {"pt"}, "DE": {"de"}, "MX": {"es"}, "JP": {"ja"}, "CH": {"de", "fr", "it"},
		"KE": {"sw"}, "ET": {"am"}, "PL": {"pl"}, "VN": {"vi"}, "EG": {"ar"},
	}
	for cc, want := range cases {
		assert.Equal(t, want, HomeLanguages(cc), cc)
	}
	for _, cc := range []string{"US", "GB", "AU", "NG", "IE", "IN", "CM", "AE", "SA", "QA", "KW", "BH", "OM", "", "XX", "Brazil"} {
		assert.Empty(t, HomeLanguages(cc), cc)
	}
	for _, cc := range ValidCountryCodes() {
		for _, l := range HomeLanguages(cc) {
			assert.NotEqual(t, "en", l, cc)
			assert.Equal(t, BaseTag(l), l, cc)
		}
	}
}

func TestCountryName_EveryCountryHasOne(t *testing.T) {
	for _, cc := range ValidCountryCodes() {
		assert.NotEmpty(t, CountryName(cc), cc)
	}
	assert.Equal(t, "Brazil", CountryName("br"))
	assert.Equal(t, "the United States", CountryName("US"))
	assert.Empty(t, CountryName("XX"))
	assert.Empty(t, CountryName("T1"))
}
