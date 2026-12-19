package locale

import (
	"slices"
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

// workLanguages are the languages people commonly work in beside English,
// for the countries with more than the one CLDR calls most likely, or where
// that one is not the language of work. A language only part of the country
// works in (French in Canada and Cameroon, Hindi in India, Mandarin in
// Malaysia) is left out: a seeker who has it lists it.
var workLanguages = map[string][]string{
	"KE": {"sw"}, "TZ": {"sw"}, "UG": {"sw"}, "RW": {"rw", "fr", "sw"}, "BI": {"rn", "fr", "sw"},
	"CD": {"fr", "sw"}, "SO": {"so"}, "DJ": {"fr", "so"},
	"MA": {"ar", "fr"}, "DZ": {"ar", "fr"}, "TN": {"ar", "fr"}, "LB": {"ar", "fr"}, "MR": {"ar", "fr"}, "TD": {"fr", "ar"},
	"CM": {}, "SN": {"fr"}, "CI": {"fr"}, "ML": {"fr"}, "BF": {"fr"}, "NE": {"fr"}, "BJ": {"fr"}, "TG": {"fr"},
	"GA": {"fr"}, "CG": {"fr"}, "CF": {"fr"}, "GN": {"fr"}, "MG": {"mg", "fr"}, "KM": {"fr", "ar"}, "HT": {"fr", "ht"},
	"MZ": {"pt"}, "AO": {"pt"}, "CV": {"pt"}, "GW": {"pt"}, "ST": {"pt"}, "TL": {"pt"}, "GQ": {"es", "fr"},
	"CH": {"de", "fr", "it"}, "BE": {"nl", "fr"}, "LU": {"fr", "de", "lb"}, "CA": {},
	"CY": {"el"}, "MT": {"mt"}, "BY": {"ru", "be"}, "KZ": {"ru", "kk"}, "KG": {"ru", "ky"},
	"MD": {"ro", "ru"}, "PY": {"es", "gn"}, "BO": {"es"}, "PE": {"es"},
	"GT": {"es"}, "PR": {"es"}, "AW": {"nl"}, "CW": {"nl"}, "SR": {"nl"}, "IN": {}, "LK": {"si", "ta"},
	"PK": {"ur"}, "SG": {}, "PH": {"tl", "fil"},
	"AF": {"fa", "ps"}, "BA": {"bs", "hr", "sr"},
	"ME": {"sr"}, "XK": {"sq", "sr"}, "MK": {"mk", "sq"}, "NO": {"no", "nb", "nn"}, "ZA": {},
	// Most people at work in the Gulf states came from elsewhere.
	"AE": {}, "SA": {}, "QA": {}, "KW": {}, "BH": {}, "OM": {},
	"IE": {}, "NG": {}, "GH": {}, "ZM": {}, "ZW": {}, "MW": {}, "BW": {}, "NA": {}, "LS": {}, "SZ": {}, "SL": {},
	"LR": {}, "GM": {}, "SS": {}, "SC": {"fr"}, "MU": {"fr"}, "JM": {}, "TT": {}, "BB": {}, "GY": {}, "BZ": {"es"},
	"PG": {}, "FJ": {}, "SB": {}, "VU": {"fr"}, "WS": {}, "TO": {}, "KI": {},
}

// HomeLanguages are the languages nearly everyone in a country can work in
// beside English (base BCP-47 tags): "BR" → [pt], "CH" → [de fr it]. A
// listing in one of them is open to a seeker there who never listed it.
func HomeLanguages(country string) []string {
	country = strings.ToUpper(strings.TrimSpace(country))
	if langs, ok := workLanguages[country]; ok {
		return slices.Clone(langs)
	}
	if !IsCountry(country) {
		return nil
	}
	tag, err := language.Compose(language.Und, language.MustParseRegion(country))
	if err != nil {
		return nil
	}
	base, confidence := tag.Base()
	if confidence == language.No || base.String() == "en" || base.String() == "und" {
		return nil
	}
	return []string{base.String()}
}
