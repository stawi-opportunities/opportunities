package domain

import (
	"strings"
	"unicode"
)

// maxSplitEmployerWords bounds the employer a "Title at Employer" split may
// take: a longer tail is a sentence ("Nurse at a busy clinic in the heart
// of Nairobi"), not a name.
const maxSplitEmployerWords = 8

// atTailStopWords are first words after " at " that start a phrase, not an
// employer name ("Work at Home", "Sales at Large", "Driver at Night").
var atTailStopWords = map[string]bool{
	"home": true, "night": true, "large": true,
	"least": true, "risk": true, "sea": true, "scale": true, "will": true, "any": true,
	"our": true, "your": true, "their": true, "its": true, "all": true, "once": true,
	"first": true, "last": true, "times": true, "short": true, "entry": true, "level": true,
}

// SplitTitleEmployer reads a listing titled "Title at Employer" whose
// employer is missing or is the title itself (boards that put the whole
// "Farm Poultry Attendant at Regal Bablo Farms" in both fields), and returns
// the role and the employer apart. Any other listing comes back unchanged,
// as does a title whose tail does not read as a name: a capitalised word
// (or a number) of at most maxSplitEmployerWords words that is not a
// phrase like "at home". The split is at the last " at ", so a role that
// itself holds "at" keeps it.
func SplitTitleEmployer(title, employer string) (string, string, bool) {
	t := strings.Join(strings.Fields(title), " ")
	e := strings.Join(strings.Fields(employer), " ")
	if t == "" || (e != "" && !strings.EqualFold(e, t)) {
		return title, employer, false
	}
	lower := strings.ToLower(t)
	i := strings.LastIndex(lower, " at ")
	if i <= 0 {
		return title, employer, false
	}
	role := strings.TrimSpace(strings.TrimRight(t[:i], " -–—,:|"))
	name := strings.TrimSpace(strings.TrimLeft(t[i+len(" at "):], " -–—,:|"))
	if role == "" || name == "" || len(strings.Fields(role)) == 0 {
		return title, employer, false
	}
	words := strings.Fields(name)
	if len(words) > maxSplitEmployerWords || atTailStopWords[strings.ToLower(words[0])] {
		return title, employer, false
	}
	first := []rune(words[0])[0]
	if !unicode.IsUpper(first) && !unicode.IsDigit(first) {
		return title, employer, false
	}
	return role, name, true
}
