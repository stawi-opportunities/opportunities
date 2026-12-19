package locale

import (
	"regexp"
	"sort"
	"strings"

	"golang.org/x/text/language"
)

// usStateCodes and caProvinceCodes are the two-letter subdivision codes
// boards append to a city ("Austin, TX", "Toronto, ON").
var usStateCodes = setOf(
	"al", "ak", "az", "ar", "ca", "co", "ct", "de", "fl", "ga", "hi", "id", "il", "in", "ia", "ks", "ky", "la",
	"me", "md", "ma", "mi", "mn", "ms", "mo", "mt", "ne", "nv", "nh", "nj", "nm", "ny", "nc", "nd", "oh", "ok",
	"or", "pa", "ri", "sc", "sd", "tn", "tx", "ut", "vt", "va", "wa", "wv", "wi", "wy", "dc",
)

var caProvinceCodes = setOf("ab", "bc", "mb", "nb", "nl", "ns", "nt", "nu", "on", "pe", "qc", "sk", "yt")

// usStateNames and caProvinceNames are folded full names. Georgia is left
// out on purpose: it is as much the country as the state.
var usStateNames = setOf(
	"alabama", "alaska", "arizona", "arkansas", "california", "colorado", "connecticut", "delaware", "florida",
	"hawaii", "idaho", "illinois", "indiana", "iowa", "kansas", "kentucky", "louisiana", "maine", "maryland",
	"massachusetts", "michigan", "minnesota", "mississippi", "missouri", "montana", "nebraska", "nevada",
	"new hampshire", "new jersey", "new mexico", "new york", "north carolina", "north dakota", "ohio",
	"oklahoma", "oregon", "pennsylvania", "rhode island", "south carolina", "south dakota", "tennessee", "texas",
	"utah", "vermont", "virginia", "washington", "west virginia", "wisconsin", "wyoming", "district of columbia",
)

var caProvinceNames = setOf(
	"alberta", "british columbia", "manitoba", "new brunswick", "newfoundland and labrador", "newfoundland",
	"nova scotia", "northwest territories", "nunavut", "ontario", "prince edward island", "quebec", "saskatchewan",
	"yukon",
)

func setOf(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, i := range items {
		m[i] = true
	}
	return m
}

var zipSuffix = regexp.MustCompile(`^([a-z]{2}) \d{5}(?: \d{4})?$`)

// subdivisionCountry reads a trailing US state or Canadian province segment
// of a location ("Paris, TX", "London, Ontario") and returns the country it
// means ("US", "CA") plus the segment's two-letter code when it is one. The
// first segment is the city and never counts. Empty when there is none.
func subdivisionCountry(folded []string) (country, code string) {
	for i, seg := range folded {
		if i == 0 {
			continue
		}
		if m := zipSuffix.FindStringSubmatch(seg); m != nil {
			seg = m[1]
		}
		switch {
		case usStateNames[seg]:
			return "US", ""
		case caProvinceNames[seg]:
			return "CA", ""
		case len(seg) == 2 && caProvinceCodes[seg]:
			return "CA", seg
		case len(seg) == 2 && usStateCodes[seg]:
			return "US", seg
		}
	}
	return "", ""
}

// ExplicitCountry is the country a location text names outright as a whole
// segment ("Paris, France", "UK Only"). Empty when none is named or several
// are. It never guesses from a city.
func ExplicitCountry(text string) string {
	code, _ := explicitCountry(strings.ToLower(strings.TrimSpace(text)))
	return code
}

// explicitCountry is countryInText, except that a country name leading a
// text whose later segment is a US state or Canadian province is the city
// ("Mexico, MO" is Mexico, Missouri), not the country.
func explicitCountry(text string) (string, bool) {
	code, named := countryInText(text)
	if !named {
		return "", false
	}
	segs := foldSegments(text)
	if len(segs) > 1 && segmentCountry(segs[0]) != "" {
		if sub, _ := subdivisionCountry(segs); sub != "" {
			rest, _ := countryInText(strings.Join(segs[1:], ","))
			return rest, rest != ""
		}
	}
	return code, named
}

// ValidCountryCodes lists every ISO-3166 alpha-2 code CountryCode accepts.
func ValidCountryCodes() []string {
	var codes []string
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			code := string([]rune{a, b})
			r, err := language.ParseRegion(code)
			if validCountry(r, err, code) {
				codes = append(codes, code)
			}
		}
	}
	sort.Strings(codes)
	return codes
}

// IsSubdivisionCode reports whether a two-letter code is also a US state's or
// a Canadian province's ("CA", "DE").
func IsSubdivisionCode(code string) bool {
	c := strings.ToLower(code)
	return usStateCodes[c] || caProvinceCodes[c]
}

// IsUSState reports whether s names a state of the United States, in full or
// by its upper-case code, with or without a ZIP code ("PA 17042").
func IsUSState(s string) bool {
	s = strings.TrimSpace(s)
	folded := foldCountry(s)
	if m := zipSuffix.FindStringSubmatch(folded); m != nil {
		folded, s = m[1], s[:2]
	}
	return usStateNames[folded] || (len(s) == 2 && strings.ToUpper(s) == s && usStateCodes[folded])
}

// LocationCountry is the country a location field names, for fields that
// may end in a code ("National, ZA", "SOKOTO (SKT), NG, 34269", "Nairobi,
// KEN"), a country name ("Secunda, South Africa") or only a known place.
// A bare two-letter part after a city that is also a US state or Canadian
// province code ("Boston, MA", "Nashville, TN", "Dover, DE") is never read
// as a country: the place rules decide those (Massachusetts, not Morocco).
// With no known town such a code tells nothing ("Omaha, NE" and "Zinder,
// NE" read the same), so the field names no country; a code that is only
// a state ("Plano, TX") is the state's country.
// Empty when no country can be told.
func LocationCountry(text string) string {
	s := strings.TrimSpace(text)
	if f := foldCountry(s); len(f) == 2 || len(f) == 3 {
		return CountryCode(s)
	}
	if code := ExplicitCountry(s); code != "" {
		return code
	}
	parts := strings.Split(s, ",")
	subdivision, ambiguous := "", false
	for i := len(parts) - 1; i >= 1; i-- {
		p := foldCountry(parts[i])
		switch {
		case len(p) == 2 && (usStateCodes[p] || caProvinceCodes[p]):
			if CountryCode(p) != "" {
				ambiguous = true // "GA": Georgia or Gabon
				continue
			}
			subdivision = "US"
			if caProvinceCodes[p] {
				subdivision = "CA"
			}
		case len(p) == 2 || len(p) == 3:
			if code := CountryCode(p); code != "" {
				return code
			}
		}
	}
	if code := InferCountry(s); code != "" {
		return code
	}
	// An unknown city with a code that is both a state or province and a
	// country ("Omaha, NE", "Zinder, NE", "Franceville, GA") names no
	// country we can tell; one that is only a state ("Plano, TX") is that
	// state's country.
	if ambiguous {
		return ""
	}
	return subdivision
}
