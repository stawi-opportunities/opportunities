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

// Exceptionally reserved codes (AC Ascension, CP Clipperton, DG Diego
// Garcia, EA Ceuta and Melilla, IC Canary Islands, TA Tristan da Cunha) and
// codes ISO deleted (AN, CS, FQ, NT, PC, SU, YU) are not countries a listing
// is in: a stored "AC" is a mis-parse (Acre, an abbreviation), never
// Ascension Island. Their territories resolve to the country they belong to.
func TestCountryCode_RejectsReservedAndDeletedCodes(t *testing.T) {
	cases := []struct{ in, want string }{
		{"AC", ""}, {"ac", ""}, {"CP", ""}, {"DG", ""}, {"EA", ""}, {"IC", ""}, {"TA", ""},
		{"AN", ""}, {"CS", ""}, {"FQ", ""}, {"NT", ""}, {"PC", ""}, {"SU", ""}, {"YU", ""},
		{"XX", ""}, {"", ""},
		// Kosovo's user-assigned code is the one boards and CLDR use.
		{"XK", "XK"},
		{"Canary Islands", "ES"},
		{"Ceuta and Melilla", "ES"},
		{"Ascension Island", "SH"},
		{"Tristan da Cunha", "SH"},
		{"Diego Garcia", "IO"},
		{"Clipperton Island", "FR"},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			if got := CountryCode(c.in); got != c.want {
				t.Errorf("CountryCode(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestValidCountryCodes_ExcludesReservedAndDeletedCodes(t *testing.T) {
	valid := map[string]bool{}
	for _, c := range ValidCountryCodes() {
		valid[c] = true
	}
	for _, c := range []string{"AC", "CP", "DG", "EA", "IC", "TA", "AN", "CS", "FQ", "NT", "PC", "SU", "YU"} {
		if valid[c] {
			t.Errorf("ValidCountryCodes() holds %s", c)
		}
	}
	for _, c := range []string{"KE", "NG", "ZA", "SA", "QA", "SH", "IO", "XK"} {
		if !valid[c] {
			t.Errorf("ValidCountryCodes() lacks %s", c)
		}
	}
	if n := len(valid); n != 250 {
		t.Errorf("ValidCountryCodes() has %d codes, want the 249 ISO 3166-1 codes plus XK", n)
	}
}
