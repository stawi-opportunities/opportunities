package locale

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHomeLanguages_EveryCountry(t *testing.T) {
	cases := map[string][]string{
		"BR": {"pt"}, "DE": {"de"}, "MX": {"es"}, "IN": {"hi"}, "JP": {"ja"}, "CH": {"de", "fr", "it"},
		"KE": {"sw"}, "ET": {"am"}, "PL": {"pl"}, "VN": {"vi"}, "SA": {"ar"},
	}
	for cc, want := range cases {
		assert.Equal(t, want, HomeLanguages(cc), cc)
	}
	for _, cc := range []string{"US", "GB", "AU", "NG", "IE", "", "XX", "Brazil"} {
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

func TestCountriesNamed(t *testing.T) {
	for text, want := range map[string][]string{
		"I live in Kenya": {"KE"},
		"I am in Brazil but would move to Portugal.":      {"BR", "PT"},
		"nurse in the Philippines, open to UK or Germany": {"PH", "GB", "DE"},
		"based in South Sudan":                            {"SS"},
		"Guinea-Bissau":                                   {"GW"},
		"Côte d'Ivoire et France":                         {"CI", "FR"},
		"contact us, my name is Jordan":                   nil,
		"anywhere":                                        nil,
	} {
		assert.Equal(t, want, CountriesNamed(text), text)
	}
}
