package domain

import (
	"sort"
	"strings"
	"unicode"
)

// employmentWords maps a single word of an employment type to its stored
// key.
var employmentWords = map[string]string{
	"fulltime": "full_time", "parttime": "part_time",
	"contract": "contract", "contracts": "contract", "contractor": "contract", "contractual": "contract",
	"temporary": "temporary", "temp": "temporary",
	"internship": "internship", "internships": "internship", "intern": "internship",
	"volunteer": "volunteer", "voluntary": "volunteer", "volunteering": "volunteer",
	"freelance": "freelance", "freelancer": "freelance",
	"apprenticeship": "apprenticeship", "apprentice": "apprenticeship",
	"casual": "casual",
}

// employmentPairs maps two adjacent words to the stored key.
var employmentPairs = map[[2]string]string{
	{"full", "time"}:  "full_time",
	{"part", "time"}:  "part_time",
	{"per", "diem"}:   "per_diem",
	{"fixed", "term"}: "contract",
}

// NormalizeEmploymentType returns the stored key of an employment type: the
// snake_case keys the SPA labels and the listing filters match exactly
// (full_time, part_time, contract, temporary, internship, volunteer,
// freelance, apprenticeship, per_diem, casual, other), whatever spelling the
// board used ("Full-Time", "FULL_TIME", "full time", "Contractor"). A list
// ("FULL_TIME, PART_TIME") keeps its first known type. A value naming none
// keeps its own key in the same form ("Permanent" → "permanent"), so it is
// still one facet value whatever its casing. Empty for a blank value.
func NormalizeEmploymentType(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ',', '/', '|', ';', '&':
			return true
		}
		return false
	})
	first := ""
	for _, p := range parts {
		words := employmentKeyWords(p)
		if len(words) == 0 {
			continue
		}
		if first == "" {
			first = strings.Join(words, "_")
		}
		if key := knownEmploymentType(words); key != "" {
			return key
		}
	}
	return first
}

// knownEmploymentType is the first employment type the words name, or "".
func knownEmploymentType(words []string) string {
	if len(words) == 1 && words[0] == "other" {
		return "other"
	}
	for i, w := range words {
		if i+1 < len(words) {
			if key := employmentPairs[[2]string{w, words[i+1]}]; key != "" {
				return key
			}
		}
		if key := employmentWords[w]; key != "" {
			return key
		}
	}
	return ""
}

// employmentKeyWords lowercases s and splits it into its words.
func employmentKeyWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

// EmploymentTypeKeys lists the stored keys of the employment types
// NormalizeEmploymentType knows.
func EmploymentTypeKeys() []string {
	seen := map[string]bool{"other": true}
	keys := []string{"other"}
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for _, k := range employmentWords {
		add(k)
	}
	for _, k := range employmentPairs {
		add(k)
	}
	sort.Strings(keys)
	return keys
}
