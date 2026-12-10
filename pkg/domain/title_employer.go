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
	"a": true, "an": true, "remote": true, "various": true, "multiple": true, "head": true,
	"branch": true, "ksh": true, "kes": true, "usd": true, "ugx": true, "tzs": true, "ngn": true,
	"home": true, "night": true, "large": true,
	"least": true, "risk": true, "sea": true, "scale": true, "will": true, "any": true,
	"our": true, "your": true, "their": true, "its": true, "all": true, "once": true,
	"first": true, "last": true, "times": true, "short": true, "entry": true, "level": true,
}

// orgWords mark a tail as an organisation's name, not a place or a
// phrase ("Driver at Nairobi", "Cashier at Westlands Branch" are places).
// A split needs one of them: precision over recall, since a wrong split
// writes a town into the employer.
var orgWords = map[string]bool{
	"ltd": true, "limited": true, "plc": true, "inc": true, "llc": true, "llp": true, "co": true,
	"company": true, "group": true, "holdings": true, "enterprises": true, "enterprise": true,
	"farm": true, "farms": true, "estate": true, "estates": true, "ranch": true, "dairy": true,
	"school": true, "schools": true, "academy": true, "college": true, "university": true, "institute": true,
	"kindergarten": true, "montessori": true, "nursery": true,
	"hospital": true, "clinic": true, "medical": true, "pharmacy": true, "chemist": true, "dispensary": true,
	"hotel": true, "hotels": true, "lodge": true, "resort": true, "restaurant": true, "cafe": true, "bakery": true,
	"bank": true, "sacco": true, "microfinance": true, "insurance": true,
	"foundation": true, "trust": true, "ngo": true, "society": true, "association": true, "church": true,
	"ministry": true, "agency": true, "services": true, "solutions": true, "consultants": true, "consulting": true,
	"industries": true, "manufacturers": true, "supermarket": true, "supermarkets": true, "store": true, "stores": true,
	"shop": true, "salon": true, "spa": true, "garage": true, "motors": true, "logistics": true, "transporters": true,
	"centre": true, "center": true, "home": true, "homes": true, "organisation": true, "organization": true,
	"international": true, "africa": true, "kenya": true, "uganda": true, "tanzania": true, "rwanda": true,
	"nigeria": true, "ghana": true,
}

// SplitTitleEmployer reads a listing titled "Title at Employer" whose
// employer is missing or is the title itself (boards that put the whole
// "Farm Poultry Attendant at Regal Bablo Farms" in both fields), and returns
// the role and the employer apart. Any other listing comes back unchanged,
// as does a title whose tail does not read as an organisation's name:
// capitalised (or a number), at most maxSplitEmployerWords words, not a
// phrase like "at home", and holding an organisation word (orgWords) after
// its first word. The split is at the last " at ", so a role that itself
// holds "at" keeps it.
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
	if role == "" || name == "" {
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
	// "Regal Bablo Farms", "Kenya Power Ltd": the name must carry an
	// organisation word after its first word ("Kenya" alone is a place).
	org := false
	for _, w := range words[1:] {
		if orgWords[strings.ToLower(strings.Trim(w, ".,()'’"))] {
			org = true
			break
		}
	}
	if !org {
		return title, employer, false
	}
	return role, name, true
}
