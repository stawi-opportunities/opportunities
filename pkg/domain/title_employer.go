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
	"hospital": true, "clinic": true, "pharmacy": true, "chemist": true, "dispensary": true,
	"hotel": true, "hotels": true, "lodge": true, "resort": true, "restaurant": true, "cafe": true, "bakery": true,
	"bank": true, "sacco": true, "microfinance": true, "insurance": true,
	"foundation": true, "trust": true, "ngo": true, "society": true, "association": true, "church": true,
	"ministry": true, "agency": true, "services": true, "solutions": true, "consultants": true, "consulting": true,
	"industries": true, "manufacturers": true, "supermarket": true, "supermarkets": true, "store": true, "stores": true,
	"shop": true, "salon": true, "spa": true, "garage": true, "motors": true, "logistics": true, "transporters": true,
	"centre": true, "center": true, "home": true, "homes": true, "organisation": true, "organization": true,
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
	// The last word "at" (any case), found on the words themselves: a
	// lower-cased copy can change byte offsets.
	fields := strings.Fields(t)
	at := -1
	for i := len(fields) - 1; i > 0; i-- {
		if strings.EqualFold(fields[i], "at") {
			at = i
			break
		}
	}
	if at <= 0 || at == len(fields)-1 {
		return title, employer, false
	}
	role := strings.TrimSpace(strings.TrimRight(strings.Join(fields[:at], " "), " -–—,:|"))
	name := strings.TrimSpace(strings.TrimLeft(strings.Join(fields[at+1:], " "), " -–—,:|"))
	if role == "" || name == "" {
		return title, employer, false
	}
	words := strings.Fields(name)
	if len(words) > maxSplitEmployerWords || atTailStopWords[bareWord(words[0])] {
		return title, employer, false
	}
	first := []rune(words[0])[0]
	if !unicode.IsUpper(first) && !unicode.IsDigit(first) {
		return title, employer, false
	}
	// "Regal Bablo Farms", "Serena Hotel": the name ends in an organisation
	// word ("Nairobi, Kenya" or "Nairobi Hospital Area" do not), and has a
	// word of its own besides the generic ones ("Private Clinic", "Real
	// Estate" and "Flower Farm" are kinds of place, not employers).
	last := words[len(words)-1]
	if strings.HasPrefix(last, "(") && len(words) > 1 { // "Acme Ltd (Kenya)"
		last = words[len(words)-2]
	}
	if !orgWords[bareWord(last)] {
		return title, employer, false
	}
	own := false
	for _, w := range words {
		b := bareWord(w)
		if !orgWords[b] && !genericNameWords[b] {
			own = true
			break
		}
	}
	if !own {
		return title, employer, false
	}
	return role, name, true
}

// bareWord is w lower-cased without surrounding punctuation.
func bareWord(w string) string {
	return strings.ToLower(strings.Trim(w, ".,;:!?()[]'\"’‘“”"))
}

// genericNameWords describe a kind of place, not a particular one: a tail
// made only of these and organisation words names no employer.
var genericNameWords = map[string]bool{
	"a": true, "an": true, "the": true, "private": true, "public": true, "primary": true, "secondary": true,
	"high": true, "health": true, "flower": true, "tea": true, "coffee": true, "real": true, "general": true,
	"local": true, "small": true, "big": true, "large": true, "new": true, "busy": true, "community": true,
	"family": true, "children's": true, "childrens": true, "day": true, "boarding": true, "girls": true,
	"boys": true, "mixed": true, "national": true, "county": true, "district": true, "city": true,
	"main": true, "head": true, "reputable": true, "leading": true, "well-known": true, "established": true,
	"international": true, "regional": true, "dental": true, "medical": true, "life": true, "motor": true, "eye": true, "beauty": true, "car": true,
	"poultry": true, "dairy": true, "construction": true, "security": true, "cleaning": true, "law": true,
	"accounting": true, "audit": true, "ngo": true, "of": true, "and": true, "&": true,
}
