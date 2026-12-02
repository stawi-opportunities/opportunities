package locale

import "testing"

func TestInferCountry(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		// US patterns — full country name, state names, major cities.
		{"United States", "US"},
		{"USA", "US"},
		{"New York City, NY", "US"},
		{"San Francisco, CA", "US"},
		{"Remote (United States)", "US"},
		// Germany — full, cities, with umlauts.
		{"Germany", "DE"},
		{"Frankfurt am Main", "DE"},
		{"München", "DE"},
		{"Bocholt", "DE"},
		// UK vs Ireland — Dublin should not hijack US "Dublin, OH" (we
		// don't support the US disambiguation; if that becomes common
		// we'll revisit).
		{"London, UK", "GB"},
		{"Edinburgh", "GB"},
		{"Dublin", "IE"},
		// Africa — East + West + North.
		{"Nairobi, Kenya", "KE"},
		{"Kampala", "UG"},
		{"Lagos", "NG"},
		{"Cape Town", "ZA"},
		{"Casablanca, Morocco", "MA"},
		// Southern and Horn of Africa (Workday "country" descriptors and
		// ATS location strings).
		{"South Sudan", "SS"},
		{"Juba", "SS"},
		{"Khartoum, Sudan", "SD"},
		{"Port Sudan", "SD"},
		{"Juba South Sudan", "SS"},
		{"Gaborone", "BW"},
		{"Lusaka, Zambia", "ZM"},
		{"Libreville, Gabon", "GA"},
		{"Libreville", "GA"},
		{"Maputo", "MZ"},
		{"Port Louis, Mauritius", "MU"},
		{"Windhoek", "NA"},
		{"Harare, Zimbabwe", "ZW"},
		{"Lilongwe", "MW"},
		{"Democratic Republic of the Congo", "CD"},
		{"Midrand, Gauteng", "ZA"},
		// South-East Asia sample.
		{"Clark, Pampanga", "PH"},
		{"Bangalore", "IN"},
		{"Singapore", "SG"},
		// Latin America.
		{"São Paulo", "BR"},
		{"Buenos Aires, Argentina", "AR"},
		// Unknowable / Remote — must stay empty (we'd rather cascade
		// to global than mislabel a remote listing).
		{"Remote", ""},
		{"Hybrid", ""},
		{"", ""},
		{"   ", ""},
		// Free-text nonsense.
		{"somewhere out there", ""},
	}
	for _, c := range cases {
		got := InferCountry(c.in)
		if got != c.want {
			t.Errorf("InferCountry(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Regression guards: common "substring" false positives.
func TestInferCountry_NoFalsePositives(t *testing.T) {
	// "Indiana" must not match "India" — word boundary guards it.
	if got := InferCountry("Indianapolis, Indiana"); got == "IN" {
		t.Errorf("Indianapolis wrongly inferred as India: %q", got)
	}
	// "Ghana" substring in "Alghanim" shouldn't match.
	if got := InferCountry("Alghanim Industries"); got == "GH" {
		t.Errorf("Alghanim wrongly inferred as Ghana: %q", got)
	}
}

// A trailing state or province names the US or Canada, never the country of
// a city that shares its name; ambiguous inputs stay empty.
func TestInferCountry_Subdivisions(t *testing.T) {
	cases := []struct{ in, want string }{
		{"London, ON", "CA"},
		{"London, Ontario", "CA"},
		{"Cambridge, MA", ""},
		{"Cambridge, Massachusetts", "US"},
		{"Birmingham, AL", ""},
		{"Birmingham, Alabama", "US"},
		{"Alexandria, VA", ""},
		{"Alexandria, Virginia", "US"},
		{"Athens, GA", ""},
		{"Athens, Ohio", "US"},
		{"Dublin, CA", ""},
		{"Dublin, California", "US"},
		{"Paris, TX", "US"},
		{"Paris, Texas, USA", "US"},
		{"Mexico, MO", ""},
		{"Albuquerque, New Mexico", "US"},
		{"Tbilisi, Georgia", ""},
		{"Georgia", ""},
		{"Atlanta, Georgia", "US"},
		{"Berlin, DE", "DE"},
		{"Pune, IN", "IN"},
		{"Amsterdam, NL", "NL"},
		{"Toronto, CA", "CA"},
		{"San Francisco, CA", "US"},
		{"Portland, ME", "US"},
		{"Austin, TX 78701", "US"},
		{"Halifax, NS", "CA"},
		{"Paris, France", "FR"},
		{"London, Ontario, Canada", "CA"},
		{"Cambridge", ""},
		{"London", "GB"},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			if got := InferCountry(c.in); got != c.want {
				t.Errorf("InferCountry(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestCountryCode_Aliases(t *testing.T) {
	for in, want := range map[string]string{
		"Bosnia and Herzegovina": "BA", "Bosnia & Herzegovina": "BA", "Trinidad and Tobago": "TT",
		"Palestine": "PS", "Macau": "MO", "Macao": "MO", "UK": "GB", "EU": "", "XX": "",
	} {
		if got := CountryCode(in); got != want {
			t.Errorf("CountryCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidCountryCodes(t *testing.T) {
	codes := ValidCountryCodes()
	have := map[string]bool{}
	for _, c := range codes {
		have[c] = true
	}
	for _, c := range []string{"KE", "GB", "US", "PS", "MO"} {
		if !have[c] {
			t.Errorf("missing %s", c)
		}
	}
	for _, c := range []string{"UK", "EU", "XX", "ZZ"} {
		if have[c] {
			t.Errorf("%s is not a country", c)
		}
	}
}

// East African duty stations NGO and UN boards post from, and DR Congo's
// name in the inverted ISO list form (which, split on its comma, would read
// as the Republic of the Congo).
func TestInferCountry_EastAfricanDutyStations(t *testing.T) {
	cases := map[string]string{
		"Kakuma": "KE", "Dadaab, Kenya": "KE", "Lodwar": "KE",
		"Garowe": "SO", "Baidoa, Somalia": "SO",
		"Gitega": "BI",
		"Arua":   "UG", "Gulu, Uganda": "UG",
		"Jigjiga": "ET", "Jijiga": "ET", "Gambella": "ET",
		"Kasulu": "TZ", "Kibondo": "TZ", "Zanzibar": "TZ",
		"Bukavu":                                "CD",
		"Congo, The Democratic Republic of the": "CD",
		"Kinshasa, Congo, The Democratic Republic of the": "CD",
		"Congo (the Democratic Republic of the)":          "CD",
		"Goma, Congo, Democratic Republic of":             "CD",
	}
	for in, want := range cases {
		if got := InferCountry(in); got != want {
			t.Errorf("InferCountry(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"Congo, The Democratic Republic of the":  "CD",
		"Congo (the Democratic Republic of the)": "CD",
		"Democratic Republic of the Congo":       "CD",
		"Republic of the Congo":                  "CG",
	} {
		if got := CountryCode(in); got != want {
			t.Errorf("CountryCode(%q) = %q, want %q", in, got, want)
		}
	}
	if got := InferCountry("Brazzaville, Republic of the Congo"); got == "CD" {
		t.Errorf("the Republic of the Congo read as DR Congo")
	}
}
