package locale

import "testing"

func TestCountryCode(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ZA", "ZA"},
		{"za", "ZA"},
		{" ke ", "KE"},
		{"ZAF", "ZA"},
		{"usa", "US"},
		{"SOUTH AFRICA", "ZA"},
		{"South Africa", "ZA"},
		{"Kenya", "KE"},
		{"United Kingdom", "GB"},
		{"UK", "GB"},
		{"Great Britain", "GB"},
		{"United States of America", "US"},
		{"Côte d’Ivoire", "CI"},
		{"COTE D'IVOIRE", "CI"},
		{"Ivory Coast", "CI"},
		{"DR Congo", "CD"},
		{"Deutschland", "DE"},
		{"Türkiye", "TR"},
		{"AD", "AD"},
		// Not countries: empty, never a guess.
		{"", ""},
		{"Remote", ""},
		{"EU", ""},
		{"Europe", ""},
		{"XX", ""},
		{"ZZ", ""},
		{"Gauteng", ""},
		{"Nairobi", ""},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			if got := CountryCode(c.in); got != c.want {
				t.Errorf("CountryCode(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// Location texts as boards without a country of their own send them
// (sampled from the live catalogue, where they had no country at all).
func TestInferCountry_LocationSegments(t *testing.T) {
	cases := []struct{ in, want string }{
		{"UK", "GB"},
		{"UK Only", "GB"},
		{"US Only", "US"},
		{"Remote - US", "US"},
		{"London, England, United Kingdom", "GB"},
		{"Paris, Île-de-France, France", "FR"},
		{"Amsterdam, Noord-Holland, Netherlands", "NL"},
		{"Berlin, Berlin, Deutschland", "DE"},
		{"Zurich, Zürich, Switzerland", "CH"},
		{"Sydney, Australia", "AU"},
		{"Andorra, AD", "AD"},
		{"Johannesburg, South Africa", "ZA"},
		{"Lagos, NGA", "NG"},
		{"London, Ontario, Canada", "CA"},
		// A US state that is also a country name stays the US.
		{"Atlanta, Georgia", "US"},
		// Two-letter codes other than US/UK are state or province codes.
		{"Dover, DE", ""},
		{"Mpumalanga", ""},
		{"Remote job", ""},
		{"Homeoffice", ""},
		{"Europe", ""},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			if got := InferCountry(c.in); got != c.want {
				t.Errorf("InferCountry(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestInferCountry_SeveralCountriesGiveNone(t *testing.T) {
	for _, in := range []string{
		"Portugal,  Spain", "Canada,  USA", "Paris, France; Barcelona, Spain",
		"Austria, Germany, Spain, Italy, Hungary, Portugal, Croatia - Remote",
		"New York City or London",
	} {
		if got := InferCountry(in); got != "" {
			t.Errorf("InferCountry(%q) = %q, want none", in, got)
		}
	}
	for in, want := range map[string]string{
		"Paris, France; Bordeaux, France": "FR",
		"Europe,  UAE":                    "AE",
		"Hanover":                         "DE",
		"Gilching, Bayern, Germany":       "DE",
		"Darmstadt, DE":                   "DE",
		"Opfikon":                         "CH",
	} {
		if got := InferCountry(in); got != want {
			t.Errorf("InferCountry(%q) = %q, want %q", in, got, want)
		}
	}
}
