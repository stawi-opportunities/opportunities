package locale

import (
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// countryByName maps a folded country name or alias to its ISO-3166
// alpha-2 code. Built once at init from x/text's CLDR region names, plus
// the spellings boards actually use.
var countryByName = buildCountryNames()

// countryAliases are spellings CLDR's English display names do not cover.
var countryAliases = map[string]string{
	"uk": "GB", "great britain": "GB", "britain": "GB", "england": "GB", "scotland": "GB", "wales": "GB",
	"northern ireland": "GB",
	"usa":              "US", "u s a": "US", "u s": "US", "united states of america": "US", "america": "US",
	"uae":                              "AE",
	"deutschland":                      "DE",
	"holland":                          "NL",
	"the netherlands":                  "NL",
	"nederland":                        "NL",
	"espana":                           "ES",
	"italia":                           "IT",
	"brasil":                           "BR",
	"schweiz":                          "CH",
	"suisse":                           "CH",
	"osterreich":                       "AT",
	"turkiye":                          "TR",
	"czech republic":                   "CZ",
	"ivory coast":                      "CI",
	"cote d ivoire":                    "CI",
	"cote divoire":                     "CI",
	"republic of korea":                "KR",
	"korea":                            "KR",
	"russian federation":               "RU",
	"viet nam":                         "VN",
	"drc":                              "CD",
	"dr congo":                         "CD",
	"democratic republic of the congo": "CD",
	"democratic republic of congo":     "CD",
	"republic of the congo":            "CG",
	"congo brazzaville":                "CG",
	"swaziland":                        "SZ",
	"eswatini":                         "SZ",
	"cape verde":                       "CV",
	"the gambia":                       "GM",
	"tanzania united republic of":      "TZ",
	"united republic of tanzania":      "TZ",
	"hong kong sar":                    "HK",
	"macedonia":                        "MK",
	"burma":                            "MM",
	"palestine":                        "PS",
	"state of palestine":               "PS",
	"macau":                            "MO",
	"macao":                            "MO",
	"macau sar":                        "MO",
	// Territories with an exceptionally reserved code (notCountries).
	"ascension island":  "SH",
	"tristan da cunha":  "SH",
	"diego garcia":      "IO",
	"canary islands":    "ES",
	"ceuta and melilla": "ES",
	"ceuta":             "ES",
	"melilla":           "ES",
	"clipperton island": "FR",
}

func buildCountryNames() map[string]string {
	names := make(map[string]string, 600)
	regions := display.English.Regions()
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			code := string([]rune{a, b})
			r, err := language.ParseRegion(code)
			if !validCountry(r, err, code) {
				continue
			}
			raw := regions.Name(r)
			for _, spelling := range []string{raw, strings.ReplaceAll(raw, "&", "and")} {
				if name := foldCountry(spelling); names[name] == "" {
					names[name] = code
				}
			}
			names[strings.ToLower(r.ISO3())] = code
		}
	}
	for alias, code := range countryAliases {
		names[alias] = code
	}
	return names
}

// validCountry reports whether code parsed as a current ISO-3166 country:
// not a macro-region (EU), user-assigned code or deprecated code (FX, UK).
func validCountry(r language.Region, err error, code string) bool {
	return err == nil && r.IsCountry() && r.String() == code && r.ISO3() != "ZZZ" && r.Canonicalize() == r &&
		!notCountries[code]
}

// notCountries are codes CLDR still parses as regions that are not ISO
// 3166-1 countries: the exceptionally reserved codes (Ascension, Clipperton,
// Diego Garcia, Ceuta and Melilla, Canary Islands, Tristan da Cunha) and the
// deleted ones (Netherlands Antilles, Serbia and Montenegro, French Southern
// and Antarctic Territories, Neutral Zone, Pacific Islands Trust Territory,
// USSR, Yugoslavia). No listing is in one; a stored "AC" is a mis-parse.
// Their territories resolve to the country they belong to (countryAliases).
var notCountries = map[string]bool{
	"AC": true, "CP": true, "DG": true, "EA": true, "IC": true, "TA": true,
	"AN": true, "CS": true, "FQ": true, "NT": true, "PC": true, "SU": true, "YU": true,
}

// foldCountry lowercases, strips diacritics boards drop inconsistently and
// collapses punctuation, so "Côte d’Ivoire", "COTE D'IVOIRE" and
// "Cote d Ivoire" compare equal.
func foldCountry(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = diacritics.Replace(s)
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r == '\'' || r == '’' || r == '`':
			return -1
		default:
			return ' '
		}
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

var diacritics = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ç", "c", "ñ", "n", "ß", "ss",
)

// CountryCode returns the ISO-3166 alpha-2 code for a country field: an
// alpha-2 or alpha-3 code or an English (or common native) name, in any
// case. "UK" is GB. Empty when the value is not a country, so callers never
// store a name or a typo as a country code.
func CountryCode(s string) string {
	f := foldCountry(canonicalCountryForms(s))
	if f == "" {
		return ""
	}
	if len(f) == 2 && !strings.Contains(f, " ") {
		if f == "uk" {
			return "GB"
		}
		code := strings.ToUpper(f)
		r, err := language.ParseRegion(code)
		if !validCountry(r, err, code) {
			return ""
		}
		return code
	}
	return countryByName[f]
}

// countryInText reports the country named as one whole segment of a
// location ("London, United Kingdom", "Remote (USA)", "UK Only"), and
// whether any segment named one. A text naming several countries ("Portugal,
// Spain", "Canada, USA") is a multi-country listing: named, but no single
// code. Two-letter segments count only for US and UK: other codes collide
// with state and province abbreviations ("Austin, TX", "Toronto, ON",
// "Dover, DE").
func countryInText(text string) (string, bool) {
	segs := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case ',', ';', '/', '|', '(', ')', '[', ']', '–', '—', '·', '•':
			return true
		}
		return false
	})
	found := ""
	for _, raw := range segs {
		code := segmentCountry(raw)
		if code == "" {
			continue
		}
		if found != "" && found != code {
			return "", true
		}
		found = code
	}
	return found, found != ""
}

func segmentCountry(raw string) string {
	seg := foldCountry(raw)
	for _, affix := range []string{"remote ", "fully remote ", "anywhere in "} {
		seg = strings.TrimPrefix(seg, affix)
	}
	for _, affix := range []string{" only", " based", " remote", " wide", " nationwide"} {
		seg = strings.TrimSuffix(seg, affix)
	}
	seg = strings.TrimSpace(seg)
	if len(seg) == 2 {
		switch seg {
		case "us":
			return "US"
		case "uk":
			return "GB"
		}
		return ""
	}
	// Georgia is also a US state ("Atlanta, Georgia"); the US rules handle it.
	if seg == "georgia" {
		return ""
	}
	return countryByName[seg]
}
