package locale

import (
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// IsCountry reports whether code is an upper-case ISO-3166 alpha-2 country
// code. "XX" and "T1" (Cloudflare's unknown and Tor) are not.
func IsCountry(code string) bool {
	return len(code) == 2 && CountryCode(code) == code
}

// articleNames are the names that differ from CLDR's: countries written with
// an article in a sentence ("roles in the United States") or renamed since.
var articleNames = map[string]string{
	"US": "the United States", "GB": "the United Kingdom", "NL": "the Netherlands", "PH": "the Philippines",
	"AE": "the UAE", "DO": "the Dominican Republic", "CF": "the Central African Republic",
	"BS": "the Bahamas", "GM": "the Gambia", "MV": "the Maldives", "KM": "the Comoros",
	"CD": "DR Congo", "CG": "Congo (Brazzaville)", "CI": "Côte d'Ivoire", "SZ": "Eswatini", "MK": "North Macedonia",
}

// CountryName is a country's English name as it reads in a sentence; ""
// when code is not a country.
func CountryName(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if !IsCountry(code) {
		return ""
	}
	if n := articleNames[code]; n != "" {
		return n
	}
	return display.English.Regions().Name(language.MustParseRegion(code))
}

// Names returns every country name and alias, folded and as CLDR writes it in
// lower case ("cote d ivoire", "côte d’ivoire"), with its ISO-3166 alpha-2
// code; not the three-letter codes, which are also ordinary words.
func Names() map[string]string {
	out := make(map[string]string, len(countryByName))
	for name, code := range countryByName {
		if len(name) == 3 && name != "uae" && name != "usa" && name != "drc" {
			continue
		}
		out[name] = code
	}
	for code := range regionByCountry {
		out[strings.ToLower(display.English.Regions().Name(language.MustParseRegion(code)))] = code
	}
	return out
}
