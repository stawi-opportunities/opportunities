package locale

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
)

//go:embed languages.json
var languagesJSON []byte

// languageList is every language the site offers, and those spoken at work in
// each country beside English. The site reads the same file
// (ui/app/src/onboarding/basics.ts), so both know a language by one code.
var languageList = func() (list struct {
	Languages []struct {
		Code string   `json:"code"` // ISO 639-1, or 639-3 when it has none
		Name string   `json:"name"`
		Also []string `json:"also"` // other names and codes
	} `json:"languages"`
	Countries map[string][]string `json:"countries"`
}) {
	if err := json.Unmarshal(languagesJSON, &list); err != nil {
		panic("locale: languages.json: " + err.Error())
	}
	return list
}()

// languageCodes maps each code, in all its spellings, and languageNames each
// folded name, to the one code.
var languageCodes, languageNames = func() (codes, names map[string]string) {
	codes, names = map[string]string{}, map[string]string{}
	for _, l := range languageList.Languages {
		codes[l.Code] = l.Code
		for _, name := range append([]string{l.Name}, l.Also...) {
			if len(name) == 2 {
				codes[name] = l.Code
				continue
			}
			names[foldCountry(name)] = l.Code
		}
	}
	return codes, names
}()

// LanguageCode is the one code of a language tag: "fil" and "tl" are "tl",
// "nb" and "nn" are "no", "pt-BR" is "pt". A tag not on the list is returned
// as its base tag.
func LanguageCode(tag string) string {
	base := BaseTag(tag)
	if code := languageCodes[base]; code != "" {
		return code
	}
	if code := languageNames[base]; code != "" {
		return code
	}
	return base
}

// LanguagesIn are the codes of the languages an entry names, as people and
// CVs write them: "pt-BR", "Kiswahili (native)", "English and French".
func LanguagesIn(entry string) []string {
	base := BaseTag(entry)
	if code := languageCodes[base]; code != "" {
		return []string{code}
	}
	if len(strings.TrimSpace(entry)) == 2 {
		return []string{base}
	}
	var out []string
	words := strings.Fields(foldCountry(entry))
	for i := 0; i < len(words); i++ {
		// The longest name first: "Haitian Creole", "Southern Sotho".
		for n := min(3, len(words)-i); n > 0; n-- {
			if code := languageNames[strings.Join(words[i:i+n], " ")]; code != "" {
				if !slices.Contains(out, code) {
					out = append(out, code)
				}
				i += n - 1
				break
			}
		}
	}
	return out
}

// WorkLanguages are the languages people in a country work in beside English.
func WorkLanguages(country string) []string {
	return languageList.Countries[strings.ToUpper(strings.TrimSpace(country))]
}
