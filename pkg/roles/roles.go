// Package roles names everyday occupations the way East African job seekers
// and small employers write them, in English and Swahili ("cook", "chef",
// "mpishi"; "watchman", "askari", "security guard"). Search widens a query
// with a term's other names, and matching gives a seeker's role its other
// names, so "mpishi" finds a "Cook" listing and a "Cook" seeker an ad that
// says "Tunatafuta mpishi".
package roles

import (
	"strings"
	"unicode"
)

// group is one occupation: its usual English and Swahili names, then other
// names and spellings (aliases, Swahili plurals) that search also reads.
type group struct {
	en, sw  string
	aliases []string
	// unless maps a name to words whose presence means that name was not
	// meant: search lexes "In-house Help Desk" as … house, help, so the
	// phrase "house help" matches it. Only that name is ruled out; "nanny"
	// still finds "Nanny needed, in-house accommodation".
	unless map[string][]string
}

var groups = []group{
	{en: "cook", sw: "mpishi", aliases: []string{"chef", "wapishi", "kitchen hand"}},
	{en: "security guard", sw: "mlinzi", aliases: []string{"watchman", "askari", "walinzi", "night guard", "gateman"}},
	{en: "driver", sw: "dereva", aliases: []string{"madereva", "chauffeur"}},
	{en: "house help", sw: "mfanyakazi wa nyumbani", aliases: []string{"househelp", "housegirl", "house girl",
		"house maid", "housemaid", "maid", "nanny", "domestic worker", "msichana wa kazi", "dada wa kazi", "yaya"},
		unless: map[string][]string{"house help": {"in-house"}}},
	{en: "farm worker", sw: "mkulima", aliases: []string{"farm hand", "farmhand", "shamba boy", "shamba", "farm labourer", "wakulima"}},
	{en: "gardener", sw: "mtunza bustani", aliases: []string{"shamba boy", "groundsman"}},
	{en: "cleaner", sw: "msafishaji", aliases: []string{"janitor", "wasafishaji", "cleaning staff"}},
	{en: "waiter", sw: "mhudumu", aliases: []string{"waitress", "wahudumu", "waiting staff"}},
	{en: "shop attendant", sw: "muuzaji", aliases: []string{"shop assistant", "shopkeeper", "sales attendant", "wauzaji"}},
	{en: "mason", sw: "fundi wa mjengo", aliases: []string{"construction worker", "mjengo"}},
	{en: "casual worker", sw: "kibarua", aliases: []string{"casual labourer", "general worker", "general labourer", "vibarua", "casuals"}},
	{en: "motorcycle rider", sw: "boda boda", aliases: []string{"boda", "boda boda rider", "delivery rider"}},
	{en: "plumber", sw: "fundi bomba"},
	{en: "electrician", sw: "fundi umeme"},
	{en: "mechanic", sw: "fundi magari", aliases: []string{"fundi wa magari"}},
	{en: "tailor", sw: "fundi cherehani", aliases: []string{"fundi nguo"}},
	{en: "carpenter", sw: "seremala", aliases: []string{"fundi seremala"}},
	{en: "hairdresser", sw: "msusi", aliases: []string{"salonist", "fundi nywele", "wasusi", "hair stylist", "braider", "hair braider"}},
	{en: "barber", sw: "kinyozi", aliases: []string{"vinyozi"}},
	{en: "teacher", sw: "mwalimu", aliases: []string{"walimu"}},
	{en: "nurse", sw: "muuguzi", aliases: []string{"wauguzi"}},
	{en: "doctor", sw: "daktari", aliases: []string{"madaktari"}},
	{en: "soldier", sw: "mwanajeshi", aliases: []string{"wanajeshi"}},
	{en: "police officer", sw: "polisi", aliases: []string{"police constable", "policeman", "policewoman"}},
	{en: "seafarer", sw: "baharia", aliases: []string{"mabaharia", "seaman", "seamen"}},
	{en: "pilot", sw: "rubani", aliases: []string{"marubani"}},
}

// Occupations returns every occupation's names, its English name first
// then its Swahili name and the rest. The job classifier
// (pkg/opportunity) is tested to file each name under one category.
func Occupations() [][]string {
	out := make([][]string, 0, len(groups))
	for _, g := range groups {
		out = append(out, g.terms())
	}
	return out
}

// terms is every name of g, English and Swahili first.
func (g group) terms() []string {
	return append([]string{g.en, g.sw}, g.aliases...)
}

// words splits text into lower-case letter/digit words.
func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

// find returns where phrase (as words) first occurs in ws, or -1.
func find(ws, phrase []string) int {
	for i := 0; i+len(phrase) <= len(ws); i++ {
		match := true
		for j, p := range phrase {
			if ws[i+j] != p {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// Alternative is q with the occupation it names called another way: Name
// is that other name, Rest the rest of q's words, and Text the whole
// rewritten query ("mpishi nairobi" → Name "cook", Rest "nairobi", Text
// "cook nairobi"). A listing holding any of Unless ("in-house") is not a
// match for Name.
type Alternative struct {
	Name, Rest, Text string
	Unless           []string
}

// Alternatives returns q with one occupation named another way, at most
// limit of them. q itself is not among them, and q naming no known
// occupation gives none. Where several names of occupations overlap in q,
// the longest is replaced ("security guard", not "guard").
func Alternatives(q string, limit int) []Alternative {
	ws := words(q)
	if len(ws) == 0 || limit <= 0 {
		return nil
	}
	var out []Alternative
	seen := map[string]bool{strings.Join(ws, " "): true}
	for _, g := range groups {
		start, length := -1, 0
		for _, t := range g.terms() {
			tw := words(t)
			if len(tw) <= length {
				continue
			}
			if i := find(ws, tw); i >= 0 {
				start, length = i, len(tw)
			}
		}
		if start < 0 {
			continue
		}
		rest := strings.Join(append(append([]string{}, ws[:start]...), ws[start+length:]...), " ")
		for _, t := range g.terms() {
			name := strings.Join(words(t), " ")
			text := strings.Join(append(append(append([]string{}, ws[:start]...), words(t)...), ws[start+length:]...), " ")
			if seen[text] {
				continue
			}
			seen[text] = true
			out = append(out, Alternative{Name: name, Rest: rest, Text: text, Unless: g.unless[name]})
			if len(out) == limit {
				return out
			}
		}
	}
	return out
}

// QueryVariants is the Text of each of q's Alternatives.
func QueryVariants(q string, limit int) []string {
	alts := Alternatives(q, limit)
	out := make([]string, 0, len(alts))
	for _, a := range alts {
		out = append(out, a.Text)
	}
	return out
}

// Equivalents returns the other usual names (English and Swahili, written
// as titles) of the occupation title names, when the title is just that occupation ("Mpishi"
// → "cook"; "Cook" → "mpishi"; "Watchman" → "security guard", "mlinzi").
// A title that says more ("Head Chef", "Pastry Cook") gets none: its own
// words are more precise than the plain occupation.
func Equivalents(title string) []string {
	tw := strings.Join(words(title), " ")
	if tw == "" {
		return nil
	}
	var out []string
	add := func(s string) {
		if s == tw {
			return
		}
		s = strings.ToUpper(s[:1]) + s[1:] // a title: "Cook", "Mfanyakazi wa nyumbani"
		for _, o := range out {
			if o == s {
				return
			}
		}
		out = append(out, s)
	}
	for _, g := range groups {
		for _, t := range g.terms() {
			if strings.Join(words(t), " ") == tw {
				add(g.en)
				add(g.sw)
				break
			}
		}
	}
	return out
}

// Canonical returns the usual English name of the occupation text names,
// written as a title, when text is just that occupation in any of its
// names ("mpishi" → "Cook", "Askari" → "Security guard"); ok is false for
// anything else.
func Canonical(text string) (string, bool) {
	tw := strings.Join(words(text), " ")
	if tw == "" {
		return "", false
	}
	for _, g := range groups {
		for _, t := range g.terms() {
			if strings.Join(words(t), " ") == tw {
				return strings.ToUpper(g.en[:1]) + g.en[1:], true
			}
		}
	}
	return "", false
}
