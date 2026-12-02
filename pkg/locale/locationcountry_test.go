package locale

import "testing"

// A two-letter part after a city that is also a US state or Canadian
// province code is the state: a US job must never read as African.
func TestLocationCountry(t *testing.T) {
	for in, want := range map[string]string{
		"ZA":                          "ZA",
		"KEN":                         "KE",
		"National, ZA":                "ZA",
		"Windhoek, NA":                "NA",
		"SOKOTO (SKT), NG, 34269":     "NG",
		"Nairobi, KEN":                "KE",
		"Secunda, South Africa":       "ZA",
		"Kenya":                       "KE",
		"Boston, MA":                  "US",
		"Nashville, TN":               "US",
		"Atlanta, GA":                 "US",
		"Columbia, SC":                "",
		"Omaha, NE":                   "",
		"Lake Charles, LA":            "",
		"Dover, DE":                   "",
		"Lake Charles, United States": "US",
		"Ibese Plant":                 "",
		"Plano, TX":                   "US",
		"Toronto, ON":                 "CA",
		// Unknown African cities whose country code is also a US state:
		// never the US.
		"Franceville, GA": "",
		"Victoria, SC":    "",
		"Mahé, SC":        "",
		"Agadir, MA":      "",
		"Fes, MA":         "",
		// A known African town settles the code: Libreville is Gabon's.
		"Libreville, GA": "GA",
		"Sfax, TN":       "",
		"Zinder, NE":     "",
		"Omdurman, SD":   "",
		"Niamey, NE":     "NE",
		"Rabat, MA":      "MA",
	} {
		if got := LocationCountry(in); got != want {
			t.Errorf("LocationCountry(%q) = %q, want %q", in, got, want)
		}
	}
}
