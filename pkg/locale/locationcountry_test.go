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
		"Rabat, MA":                   "MA",
		"Boston, MA":                  "US",
		"Nashville, TN":               "US",
		"Atlanta, GA":                 "US",
		"Columbia, SC":                "US",
		"Omaha, NE":                   "US",
		"Lake Charles, LA":            "US",
		"Dover, DE":                   "US",
		"Lake Charles, United States": "US",
		"Ibese Plant":                 "",
	} {
		if got := LocationCountry(in); got != want {
			t.Errorf("LocationCountry(%q) = %q, want %q", in, got, want)
		}
	}
}
