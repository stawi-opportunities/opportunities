package locale

import (
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/market"
)

// Every country of an African labour-market region is African by the one
// list (market.AfricaCountries), and so is every country of the launch
// market.
func TestAfricanRegionsAgreeWithTheMarket(t *testing.T) {
	for country, region := range regionByCountry {
		if len(region) > 7 && string(region[len(region)-7:]) == "_africa" && !market.IsAfrica(country) {
			t.Errorf("%s (%s) is missing from market.AfricaCountries", country, region)
		}
		if market.IsAfrica(country) && (len(region) <= 7 || string(region[len(region)-7:]) != "_africa") {
			t.Errorf("%s is African but its region is %s", country, region)
		}
	}
	for _, cc := range market.Countries() {
		if !IsAfrican(cc) {
			t.Errorf("launch market country %s is not African", cc)
		}
	}
}

// CountryIn reads the country of a URL slug anywhere in the world; a slug
// naming none, or several, gives none.
func TestCountryIn(t *testing.T) {
	for text, want := range map[string]string{
		"/job/Geneva-Programme-Officer/1/":               "CH",
		"/job/Nairobi-National-Project-Coordinator-NOA/": "KE",
		"/job/Manila%2C-Philippines-Nurse/":              "PH",
		"/job/Berlin-Cook/2/":                            "DE",
		"/job/New-Delhi-India-Driver/":                   "IN",
		"/job/South-Korea-Welder/":                       "KR",
		"/job/New-Jersey-Guard/":                         "",
		"/job/Driver-France-or-Spain/":                   "",
		"/job/Programme-Officer/":                        "",
	} {
		if got := CountryIn(text); got != want {
			t.Errorf("CountryIn(%q) = %q, want %q", text, got, want)
		}
	}
}
