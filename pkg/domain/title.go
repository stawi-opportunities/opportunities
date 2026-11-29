package domain

import (
	"html"
	"strings"
	"unicode"
)

// CleanTitle is the display form of a listing title or employer name:
// HTML entities decoded (boards often double-escape, so "&amp;amp;" ends up
// as "&"), whitespace collapsed, and a shouted ALL-CAPS title recased
// (see DisplayCase). It is idempotent, so it is safe at ingest and again on
// read.
func CleanTitle(s string) string {
	return DisplayCase(DecodeEntities(s))
}

// DecodeEntities unescapes HTML entities, repeatedly for double-escaped
// input, and collapses whitespace (including the non-breaking spaces
// "&nbsp;" decodes to).
func DecodeEntities(s string) string {
	for range 3 {
		next := html.UnescapeString(s)
		if next == s {
			break
		}
		s = next
	}
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

// DisplayCase recases a title written in capitals ("IT OFFICER – SOFTWARE
// DEVELOPMENT") to title case ("IT Officer – Software Development"). A
// title is shouted when most of its words of four or more letters are all
// capitals; otherwise it is returned unchanged. Only the all-capital words
// are recased, so a mixed title keeps its own casing. Acronyms keep their
// capitals: known ones of any length, and unknown two- and three-letter
// words that are not common English words ("KRA", "ICT", "HR").
func DisplayCase(s string) string {
	runs := letterRuns(s)
	long, shouted := 0, 0
	for _, r := range runs {
		w := s[r[0]:r[1]]
		if runeCount(w) < 4 {
			continue
		}
		long++
		if isAllUpper(w) {
			shouted++
		}
	}
	if shouted == 0 || shouted*2 <= long {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	prev := 0
	for i, r := range runs {
		w := s[r[0]:r[1]]
		b.WriteString(s[prev:r[0]])
		prefix := strings.HasPrefix(s[r[1]:], "-") // CO-ORDINATOR, NON-PROFIT
		first := i == 0 || startsClause(s[prev:r[0]])
		if strings.EqualFold(w, "it") && !techRunNeighbour(s, runs, i) {
			// A shouted "IT" is the acronym only next to a technology
			// noun ("IT EQUIPMENT"); "AS IT MAY BE" is the pronoun.
			b.WriteString(capitalise(strings.ToLower(w)))
		} else {
			b.WriteString(recaseWord(w, first, prefix))
		}
		prev = r[1]
	}
	b.WriteString(s[prev:])
	return b.String()
}

// recaseWord returns the display form of one all-letters word of a shouted
// title; hyphenPrefix is set when a hyphen follows it. Words that are not
// all capitals are left alone.
func recaseWord(w string, first, hyphenPrefix bool) string {
	if !isAllUpper(w) {
		return w
	}
	lower := strings.ToLower(w)
	if _, ok := titleAcronyms[lower]; ok {
		return w
	}
	// The first part of a hyphenated word is an ordinary word unless it
	// is a known acronym: "Co-Ordinator", "Pre-Sales", "E-Commerce".
	if hyphenPrefix {
		return capitalise(lower)
	}
	n := runeCount(w)
	if _, small := titleSmallWords[lower]; small {
		if first {
			return capitalise(lower)
		}
		return lower
	}
	if n <= 3 {
		if _, word := titleShortWords[lower]; word {
			return capitalise(lower)
		}
		return w // an unknown short capital word reads as an acronym
	}
	return capitalise(lower)
}

func techRunNeighbour(s string, runs [][2]int, i int) bool {
	words := make([]string, len(runs))
	for k, r := range runs {
		words[k] = s[r[0]:r[1]]
	}
	return AcronymContext(words, i)
}

// AcronymContext reports whether words[i] of a shouted title ("IT") reads
// as the acronym: first in the title, next to a technology noun ("IT
// EQUIPMENT"), or after a word that introduces a department ("HEAD OF IT").
// Otherwise it is the pronoun ("AS IT MAY BE REQUIRED", "PAINTING IT").
func AcronymContext(words []string, i int) bool {
	if i == 0 {
		return true
	}
	if IsTechNoun(words[i-1]) || (i+1 < len(words) && IsTechNoun(words[i+1])) {
		return true
	}
	_, intro := acronymIntroducers[strings.ToLower(words[i-1])]
	return intro
}

var acronymIntroducers = setOf("of", "for", "in", "head", "senior", "junior", "lead", "chief", "and")

// IsTechNoun reports whether w is a noun an acronym such as IT sits next
// to in a shouted title ("IT EQUIPMENT", "IT SUPPORT").
func IsTechNoun(w string) bool {
	_, ok := techNouns[strings.ToLower(w)]
	return ok
}

var techNouns = setOf("equipment", "services", "service", "support", "systems", "system", "infrastructure",
	"hardware", "software", "consultancy", "solutions", "network", "networks", "officer", "technician",
	"department", "engineer", "analyst", "specialist", "manager", "products", "product", "project", "projects",
	"admin", "security", "training", "audit", "accessories", "consumables", "devices")

// startsClause reports whether the separator before a word opens a new
// clause ("Officer – Head", "Manager: Of"), where a small word is
// capitalised.
func startsClause(sep string) bool {
	return strings.ContainsAny(sep, "–—:|(/")
}

func capitalise(lower string) string {
	for i, r := range lower {
		return string(unicode.ToUpper(r)) + lower[i+len(string(r)):]
	}
	return lower
}

// letterRuns returns the [start,end) byte ranges of maximal letter runs. An
// apostrophe between letters stays inside the run ("MANAGER'S").
func letterRuns(s string) [][2]int {
	var out [][2]int
	start := -1
	rs := []rune(s)
	pos := 0
	for i, r := range rs {
		size := len(string(r))
		inner := (r == '\'' || r == '’') && start >= 0 && i+1 < len(rs) && unicode.IsLetter(rs[i+1])
		if unicode.IsLetter(r) || inner {
			if start < 0 {
				start = pos
			}
		} else if start >= 0 {
			out = append(out, [2]int{start, pos})
			start = -1
		}
		pos += size
	}
	if start >= 0 {
		out = append(out, [2]int{start, pos})
	}
	return out
}

func isAllUpper(w string) bool {
	seen := false
	for _, r := range w {
		if unicode.IsLetter(r) {
			if !unicode.IsUpper(r) {
				return false
			}
			seen = true
		}
	}
	return seen
}

func runeCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// titleSmallWords stay lower case inside a title.
// English, French and Portuguese, for Francophone and Lusophone boards.
var titleSmallWords = setOf("a", "an", "and", "as", "at", "but", "by", "for", "from", "in",
	"into", "nor", "of", "on", "or", "per", "the", "to", "via", "with", "vs",
	"de", "du", "des", "d", "la", "le", "les", "l", "et", "en", "au", "aux", "pour", "sur",
	"da", "do", "dos", "das", "e", "em", "na", "no", "para", "com")

// titleShortWords are ordinary two- and three-letter words that are
// recased; any other short capital word is kept as an acronym.
var titleShortWords = setOf("new", "all", "any", "our", "key", "top", "lab", "bus", "car", "van",
	"art", "law", "sea", "air", "oil", "gas", "tea", "day", "man", "men", "aid", "job", "web",
	"app", "fun", "big", "low", "old", "one", "two", "six", "ten", "end", "dry", "wet", "hot",
	"sub", "pro", "box", "pay", "tax", "nut", "pet", "toy", "spa", "gym", "bar", "hub", "kid",
	"mid", "own", "out", "off", "up", "go", "be", "we", "my", "is", "are", "not", "you", "can",
	"get", "use", "led", "may", "co", "non", "pre", "re", "ex", "rep", "vet", "sr", "jr", "mgr", "asst")

// titleAcronyms keep their capitals in any title.
var titleAcronyms = setOf(
	"it", "hr", "qa", "ui", "ux", "ai", "ml", "bi", "pr", "pa", "md", "gm", "vp", "un", "eu", "us", "uk",
	"ceo", "cfo", "coo", "cto", "cio", "cmo", "ict", "ngo", "sap", "aws", "gcp", "sql", "php", "seo",
	"crm", "erp", "kyc", "aml", "hse", "she", "ehs", "csr", "fmcg", "sme", "smes", "hvac", "mep",
	"usaid", "unicef", "unhcr", "undp", "unfpa", "unops", "unep", "who", "wfp", "ifrc", "icrc",
	"kcse", "kcpe", "acca", "cpa", "cips", "cima", "cfa", "frm", "pmp", "iata", "icao", "fico",
	"gbv", "sgbv", "ohs", "rn", "bsc", "msc", "mba", "phd", "dba", "ios", "api",
	"sre", "devops", "nhif", "nssf", "kra", "ura", "tra", "firs", "gra", "sars", "ii", "iii", "iv",
	"vi", "vii", "viii", "ix", "xi", "xii",
)

func setOf(words ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(words))
	for _, w := range words {
		m[w] = struct{}{}
	}
	return m
}
