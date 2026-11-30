package v1

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/stawi-opportunities/opportunities/pkg/geocode"
)

// In job side-chat the model sees the listing in view, so its extraction can
// lift the listing's title, country or salary into the seeker's preferences.
// groundOpportunityFields keeps a changed preference only when the seeker's
// own statements this turn (their message, an uploaded CV, a LinkedIn they
// gave) state it, or when they confirmed that field with an explicit action.
// Everything else keeps its prior value.
//
// The check is lexical on purpose. A value is grounded when the words that
// express it appear in what the seeker stated. Questions are not statements:
// a clause that ends in "?" or opens like a question ("Is this a senior
// role?", "Does it pay 120000?") grounds nothing. The listing is never
// consulted.

// confirmable lists the preference fields a confirm action may name.
var confirmable = map[string]bool{
	"target_job_title": true, "experience_level": true, "job_search_status": true,
	"salary": true, "preferred_regions": true, "preferred_countries": true,
	"preferred_timezones": true, "preferred_languages": true, "job_types": true,
	"work_modes": true, "country": true, "linkedin": true,
}

// confirmedSet keeps the known field names from a request's confirm list.
//
// confirm_fields is server support for an explicit confirm action (a button
// that saves a value the assistant proposed). No client sends it yet; it
// must only ever be sent from such an explicit seeker action, never filled
// automatically, or it would bypass grounding.
func confirmedSet(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		switch n {
		case "salary_min", "salary_max", "salary_expectation", "currency":
			n = "salary"
		}
		if confirmable[n] {
			out[n] = true
		}
	}
	return out
}

// seekerText is what the seeker stated this turn, normalised for matching.
type seekerText struct {
	clauses []clause
	numbers []float64
}

// clause is one stated clause. Words in a negated scope ("not remote",
// "anywhere but Kenya") are blanked out, so they ground nothing.
type clause struct {
	raw    string
	norm   string   // lower case, punctuation as spaces, single-spaced, padded
	words  []string // normalised words, negated ones blanked
	tokens []string // the same words in their written case
	stems  []string
}

const blank = "\x00"

var (
	nonWord       = regexp.MustCompile(`[^\p{L}\p{N}+#]+`)
	clauseSplit   = regexp.MustCompile(`[.!;]+(?:\s+|$)|\n+|\?`)
	questionStart = map[string]bool{
		"is": true, "isn't": true, "does": true, "do": true, "did": true, "what": true, "where": true,
		"how": true, "can": true, "could": true, "will": true, "would": true, "are": true,
		"which": true, "who": true, "when": true, "why": true, "should": true, "am": true,
	}
	// listingRefs are words that point a question at the listing in view.
	listingRefs = map[string]bool{"this": true, "it": true, "its": true, "that": true, "here": true}
	// listingNouns after "the" point at the listing in view ("the salary").
	listingNouns = map[string]bool{
		"role": true, "job": true, "position": true, "salary": true, "pay": true, "company": true,
		"employer": true, "listing": true, "post": true, "posting": true, "vacancy": true, "opening": true,
	}
	// negationCues open a negated scope. Contractions arrive split ("don",
	// "t"); contractionStems are negations only when "t" follows.
	negationCues = map[string]bool{
		"not": true, "no": true, "never": true, "nor": true, "neither": true, "dont": true, "wont": true,
		"cant": true, "except": true, "excluding": true, "without": true, "avoid": true,
	}
	contractionStems = map[string]bool{
		"don": true, "won": true, "can": true, "isn": true, "doesn": true, "aren": true, "didn": true,
		"wouldn": true, "shouldn": true, "couldn": true, "haven": true, "wasn": true, "weren": true, "hasn": true,
	}
	// negationPairs open a negated scope as a bigram ("anywhere but Kenya").
	negationPairs = map[[2]string]bool{
		{"anywhere", "but"}: true, {"anything", "but"}: true, {"other", "than"}: true,
		{"rather", "than"}: true, {"apart", "from"}: true,
	}
	// notNegations follow a cue without negating ("not just remote",
	// "no less than 150k", "don't mind remote", "no problem").
	notNegations = map[string]bool{
		"just": true, "only": true, "mind": true, "less": true, "fewer": true, "lower": true, "more": true,
		"problem": true, "worries": true, "issue": true, "doubt": true,
	}
	// wantVerbs after a cue negate the rest of the clause ("I'm not looking
	// for anything in Kenya", "I don't want remote").
	wantVerbs = map[string]bool{
		"looking": true, "interested": true, "want": true, "wants": true, "prefer": true, "like": true,
		"keen": true, "seeking": true, "considering": true, "open": true, "need": true,
	}
	// scopeBreaks end a negated scope ("not remote but hybrid").
	scopeBreaks = map[string]bool{"but": true, "instead": true, "however": true}
	// segmentSplit separates the parts of a clause a negation cannot cross.
	segmentSplit = regexp.MustCompile(`[,;:()\[\]—–]+|\s-\s`)
)

// floorVerbs and floorWords make a refusal a floor ("won't accept less").
var (
	floorVerbs = map[string]bool{"take": true, "accept": true, "settle": true, "go": true, "work": true, "consider": true}
	floorWords = map[string]bool{"less": true, "lower": true, "under": true, "below": true}
)

// forMeAt reports "(work) for me" right after a cue at next, in segment s.
func forMeAt(words []string, seg []int, next, s int) bool {
	j := next
	if j < len(words) && seg[j] == s && (words[j] == "work" || words[j] == "suit") {
		j++
	}
	return j+1 < len(words) && seg[j+1] == s && words[j] == "for" && words[j+1] == "me" ||
		(j < len(words) && seg[j] == s && words[j] == "me" && j > next)
}

// negationWindow is how many words a negation cue covers.
const negationWindow = 4

func normWords(s string) []string {
	return strings.Fields(nonWord.ReplaceAllString(strings.ToLower(s), " "))
}

// negatedMask marks the words inside a negated scope. seg[i] is the
// comma-delimited segment of word i: a scope never crosses one.
func negatedMask(words []string, seg []int) []bool {
	mask := make([]bool, len(words))
	for i := 0; i < len(words); i++ {
		next := i + 1 // first word after the cue
		isCue := negationCues[words[i]]
		if contractionStems[words[i]] && next < len(words) && words[next] == "t" && seg[next] == seg[i] {
			isCue, next = true, next+1
		}
		if i > 0 && negationPairs[[2]string{words[i-1], words[i]}] && seg[i-1] == seg[i] {
			isCue = true
		}
		// "is not" / "does not work" open a cue like their contractions.
		if words[i] == "not" && i > 0 && (words[i-1] == "is" || words[i-1] == "does") {
			isCue = true
		}
		if !isCue {
			continue
		}
		if next < len(words) && seg[next] == seg[i] && notNegations[words[next]] {
			continue
		}
		// "won't take less than 100k" states a floor, not a refusal.
		if next+1 < len(words) && seg[next+1] == seg[i] && floorVerbs[words[next]] && floorWords[words[next+1]] {
			continue
		}
		// "Onsite isn't for me", "Contract doesn't work for me": the
		// negation is after the value; negate what comes before it.
		if forMeAt(words, seg, next, seg[i]) {
			for j := i - 1; j >= 0 && seg[j] == seg[i]; j-- {
				if j == i-1 && (words[j] == "is" || words[j] == "does") {
					continue
				}
				mask[j] = true
			}
			continue
		}
		// "not … looking / want / prefer …" negates the rest of the clause.
		rest := false
		for j := next; j < len(words) && j < next+2 && seg[j] == seg[i]; j++ {
			if wantVerbs[words[j]] {
				rest = true
			}
		}
		for j := next; j < len(words) && seg[j] == seg[i]; j++ {
			if !rest && j >= next+negationWindow {
				break
			}
			if scopeBreaks[words[j]] && (j == 0 || !negationPairs[[2]string{words[j-1], words[j]}]) {
				break
			}
			mask[j] = true
		}
	}
	return mask
}

func newClause(raw string) clause {
	var tokens []string
	var seg []int
	for n, part := range segmentSplit.Split(raw, -1) {
		for _, tk := range strings.Fields(nonWord.ReplaceAllString(part, " ")) {
			tokens = append(tokens, tk)
			seg = append(seg, n)
		}
	}
	words := make([]string, len(tokens))
	for i, tk := range tokens {
		words[i] = strings.ToLower(tk)
	}
	blankCompoundNames(words, tokens)
	mask := negatedMask(words, seg)
	for i := range words {
		if mask[i] {
			words[i], tokens[i] = blank, blank
		}
	}
	stems := make([]string, len(words))
	for i, w := range words {
		stems[i] = stem(w)
	}
	return clause{raw: raw, norm: " " + strings.Join(words, " ") + " ", words: words, tokens: tokens, stems: stems}
}

// compoundNames are phrases whose words would otherwise each name a country
// ("Latin American" is not the US, "British Columbia" is not the UK).
var compoundNames = [][]string{
	{"latin", "american"}, {"south", "american"}, {"central", "american"}, {"north", "american"},
	{"african", "american"}, {"british", "columbia"}, {"new", "mexico"}, {"new", "england"},
	{"new", "south", "wales"}, {"west", "indian"}, {"east", "indian"},
}

// blankCompoundNames blanks compound place phrases so their parts ground
// no country.
func blankCompoundNames(words, tokens []string) {
	for _, phrase := range compoundNames {
		for i := 0; i+len(phrase) <= len(words); i++ {
			if slices.Equal(words[i:i+len(phrase)], phrase) {
				for j := i; j < i+len(phrase); j++ {
					words[j], tokens[j] = blank, blank
				}
			}
		}
	}
}

// statedNumbers reads a clause's numbers, skipping those in a negated scope.
func (c clause) statedNumbers() []float64 {
	var out []float64
	for _, m := range numberRe.FindAllStringSubmatchIndex(c.raw, -1) {
		at := len(strings.Fields(nonWord.ReplaceAllString(c.raw[:m[0]], " ")))
		if at < len(c.words) && c.words[at] == blank {
			continue
		}
		out = append(out, numbersIn(c.raw[m[0]:m[1]])...)
	}
	return out
}

// isListingQuestion reports a question about the listing in view ("Is this
// remote?", "Does it pay 120000?", "What is the salary here?"). Those are
// not statements of preference. A request to the assistant ("Can you find
// me accounting roles in Kenya?") still is one.
func isListingQuestion(words []string, endsWithQuestionMark bool) bool {
	if len(words) == 0 {
		return false
	}
	if !endsWithQuestionMark && !questionStart[words[0]] {
		return false
	}
	// A request for more jobs is a statement even when it points at this
	// one ("Can you find me more jobs like this in Nairobi?").
	if slices.ContainsFunc(words, func(w string) bool { return requestVerbs[w] }) || asksForMoreLikeThis(words) {
		return false
	}
	// "What about Kenya?" / "How about remote?" ask for something else.
	if len(words) > 1 && (words[0] == "what" || words[0] == "how") && words[1] == "about" {
		return false
	}
	if len(words) > 1 && words[0] == "am" && words[1] == "i" {
		return true
	}
	for i, w := range words {
		if listingRefs[w] {
			return true
		}
		if w == "the" && i+1 < len(words) && listingNouns[words[i+1]] {
			return true
		}
	}
	// Without a pointer at the listing, a question is a request only when it
	// is put to the assistant or asks for supply ("Do you have…", "Are there
	// any…", "Is remote ok for me?"); a bare "150k?" is not a statement.
	return !slices.ContainsFunc(words, func(w string) bool { return requestWords[w] })
}

// requestVerbs ask for jobs; they make a question a request whatever it
// points at ("Does it pay more…" and "Is this like a senior role?" do not).
var requestVerbs = map[string]bool{
	"find": true, "show": true, "recommend": true, "search": true, "suggest": true, "send": true,
}

// asksForMoreLikeThis matches "more / similar … like this".
func asksForMoreLikeThis(words []string) bool {
	if !slices.Contains(words, "more") && !slices.Contains(words, "similar") {
		return false
	}
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "like" && words[i+1] == "this" {
			return true
		}
	}
	return false
}

// requestWords mark a question put to the assistant or asking for supply.
var requestWords = map[string]bool{
	"you": true, "me": true, "there": true, "show": true, "find": true, "any": true, "get": true, "recommend": true,
}

// statedClauses splits a message into clauses and drops the questions about
// the listing in view.
func statedClauses(msg string) []string {
	var out []string
	idx := clauseSplit.FindAllStringIndex(msg, -1)
	start := 0
	for i := 0; i <= len(idx); i++ {
		end, sep := len(msg), ""
		if i < len(idx) {
			end, sep = idx[i][0], msg[idx[i][0]:idx[i][1]]
		}
		part := strings.TrimSpace(msg[start:end])
		if i < len(idx) {
			start = idx[i][1]
		}
		if part == "" || isListingQuestion(normWords(part), sep == "?") {
			continue
		}
		out = append(out, part)
	}
	return out
}

// newSeekerText builds the grounding text from the seeker's message (its
// stated clauses only) and documents they supplied (whole).
func newSeekerText(message string, documents ...string) seekerText {
	var t seekerText
	// A job reference tag names the listing, not the seeker's words.
	for _, c := range statedClauses(stripJobRefTag(stripViewingChrome(message))) {
		t.clauses = append(t.clauses, newClause(c))
	}
	for _, d := range documents {
		if strings.TrimSpace(d) != "" {
			t.clauses = append(t.clauses, newClause(d))
		}
	}
	for _, c := range t.clauses {
		t.numbers = append(t.numbers, c.statedNumbers()...)
	}
	return t
}

// has reports whether phrase occurs as whole words in a stated clause.
func (t seekerText) has(phrase string) bool {
	p := strings.Join(normWords(phrase), " ")
	if p == "" {
		return false
	}
	for _, c := range t.clauses {
		if strings.Contains(c.norm, " "+p+" ") {
			return true
		}
	}
	return false
}

func (t seekerText) hasAny(phrases ...string) bool {
	return slices.ContainsFunc(phrases, t.has)
}

var titleStopwords = map[string]bool{"of": true, "and": true, "the": true, "a": true, "an": true, "in": true, "for": true, "to": true}

// statesTitle reports whether one stated clause holds every content word
// of value by stem ("accounting roles" states Accountant, "software
// engineering jobs" states Software Engineer).
func (t seekerText) statesTitle(value string) bool {
	var want []string
	for _, w := range normWords(value) {
		if !titleStopwords[w] {
			want = append(want, stem(w))
		}
	}
	if len(want) == 0 {
		return false
	}
	for _, c := range t.clauses {
		if !slices.ContainsFunc(want, func(s string) bool { return !slices.Contains(c.stems, s) }) {
			return true
		}
	}
	return false
}

// stem reduces a word to a crude stem by stripping common English
// suffixes, enough to equate job-title variants (accountant / accounting,
// engineer / engineering, developer / development, manager / management).
func stem(w string) string {
	for _, suf := range []string{"ments", "ment", "ings", "ing", "ants", "ant", "ance", "ers", "er", "ors", "or",
		"ists", "ist", "ions", "ion", "ies", "es", "s", "e"} {
		if len(w)-len(suf) >= 4 && strings.HasSuffix(w, suf) {
			w = strings.TrimSuffix(w, suf)
			if suf == "ies" {
				w += "y"
			}
			return stem(w)
		}
	}
	return w
}

var numberRe = regexp.MustCompile(`(?i)(\d[\d,]*(?:\.\d+)?)\s*(thousand|grand|million|mil|mn|k|m)?\b`)

// numbersIn reads the numbers in s, with their multipliers ("150k",
// "150 thousand", "1.2m", "1.2 million").
func numbersIn(s string) []float64 {
	var out []float64
	for _, m := range numberRe.FindAllStringSubmatch(s, -1) {
		v, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(m[2]) {
		case "k", "thousand", "grand":
			v *= 1_000
		case "m", "million", "mil", "mn":
			v *= 1_000_000
		}
		out = append(out, v)
	}
	return out
}

func (t seekerText) hasNumber(v float64) bool {
	return slices.Contains(t.numbers, v)
}

// countryAliases are names people use beside the ISO short names.
var countryAliases = map[string]string{
	// Demonyms name the country too ("Kenyan roles", "I'm Nigerian").
	"kenyan": "KE", "nigerian": "NG", "ghanaian": "GH", "ugandan": "UG", "south african": "ZA",
	"rwandan": "RW", "tanzanian": "TZ", "ethiopian": "ET", "egyptian": "EG", "moroccan": "MA",
	"zambian": "ZM", "zimbabwean": "ZW", "cameroonian": "CM", "senegalese": "SN", "ivorian": "CI",
	"congolese": "CD", "malawian": "MW", "mozambican": "MZ", "namibian": "NA", "botswanan": "BW",
	"motswana": "BW", "sudanese": "SD", "tunisian": "TN", "algerian": "DZ",
	// Not demonyms that are also language names (French, German, Dutch,
	// Somali, Filipino).
	"american": "US", "british": "GB", "canadian": "CA", "indian": "IN",
	"irish": "IE", "emirati": "AE",
	"australian": "AU", "saudi": "SA", "qatari": "QA",
	"usa": "US", "america": "US", "united states of america": "US", "the states": "US",
	"uk": "GB", "britain": "GB", "great britain": "GB", "england": "GB", "scotland": "GB", "wales": "GB",
	"uae": "AE", "emirates": "AE", "ivory coast": "CI", "drc": "CD", "dr congo": "CD",
	"holland": "NL", "south korea": "KR", "north korea": "KP", "russia": "RU", "czech republic": "CZ",
}

// cityWordStoplist are gazetteer city names that are also everyday words.
var cityWordStoplist = map[string]bool{"nice": true, "male": true, "mobile": true, "reading": true, "split": true}

var (
	countryNamesOnce sync.Once
	countryNames     map[string]string // lower-case name → ISO code
	cityIndex        *geocode.Geocoder
)

// countryNameTable is every ISO 3166 country's English short name, plus
// common aliases.
func countryNameTable() map[string]string {
	countryNamesOnce.Do(func() {
		countryNames = map[string]string{}
		names := display.English.Regions()
		for a := 'A'; a <= 'Z'; a++ {
			for b := 'A'; b <= 'Z'; b++ {
				r, err := language.ParseRegion(string([]rune{a, b}))
				if err != nil || !r.IsCountry() || r.String() != string([]rune{a, b}) {
					continue
				}
				if n := strings.Join(normWords(names.Name(r)), " "); n != "" {
					countryNames[n] = r.String()
				}
			}
		}
		for k, v := range countryAliases {
			countryNames[k] = v
		}
		cityIndex = geocode.New()
	})
	return countryNames
}

// namesCountry reports whether a stated clause names the country: by its
// name, a major city in it (Nairobi → KE), or its code written in capitals
// ("KE", never "us" in "help us").
func (t seekerText) namesCountry(code string) bool {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return false
	}
	names := countryNameTable()
	for _, c := range t.clauses {
		if slices.Contains(c.tokens, code) {
			return true
		}
		for n := 1; n <= 4; n++ {
			for i := 0; i+n <= len(c.words); i++ {
				gram := strings.Join(c.words[i:i+n], " ")
				if names[gram] == code {
					return true
				}
				if cityWordStoplist[gram] {
					continue
				}
				if loc, ok := cityIndex.Lookup(gram, ""); ok && loc.Country == code {
					return true
				}
			}
		}
	}
	return false
}

var experienceWords = map[string][]string{
	"entry":     {"entry", "entry level", "intern", "internship", "graduate", "new grad"},
	"junior":    {"junior", "jr"},
	"mid":       {"mid", "mid level", "intermediate"},
	"senior":    {"senior", "sr"},
	"lead":      {"lead", "principal", "staff"},
	"executive": {"executive", "director", "head of", "vp", "c level", "cxo"},
}

// levelHeads are words that, directly after a level word, make it a
// statement about seniority: a role noun ("senior accountant", "lead
// engineer") or a role word ("senior role", "lead position").
var levelHeads = map[string]bool{
	"level": true, "role": true, "roles": true, "position": true, "positions": true, "job": true, "jobs": true,
	"accountant": true, "analyst": true, "engineer": true, "developer": true, "manager": true, "designer": true,
	"officer": true, "nurse": true, "consultant": true, "architect": true, "scientist": true, "specialist": true,
	"administrator": true, "associate": true, "assistant": true, "coordinator": true, "director": true,
	"executive": true, "lawyer": true, "advocate": true, "teacher": true, "lecturer": true, "researcher": true,
	"technician": true, "programmer": true, "auditor": true, "economist": true, "doctor": true, "pharmacist": true,
	"marketer": true, "writer": true, "editor": true, "accounting": true, "engineering": true, "software": true,
	"data": true, "product": true, "project": true, "sales": true, "finance": true, "marketing": true,
}

// statesLevel reports whether a stated clause uses a level word as a
// statement about seniority: directly before a role word, or with years of
// experience in the same clause. "lead generation" is not a lead role.
func (t seekerText) statesLevel(level string) bool {
	aliases := experienceWords[level]
	for _, c := range t.clauses {
		yearsOfExperience := slices.Contains(c.words, "years") &&
			(slices.Contains(c.words, "experience") || slices.Contains(c.words, "experienced"))
		for _, a := range aliases {
			aw := normWords(a)
			for i := 0; i+len(aw) <= len(c.words); i++ {
				if !slices.Equal(c.words[i:i+len(aw)], aw) {
					continue
				}
				next := ""
				if j := i + len(aw); j < len(c.words) {
					next = c.words[j]
				}
				if levelHeads[next] || yearsOfExperience || slices.Contains(c.words, "seniority") {
					return true
				}
			}
		}
	}
	return false
}

var searchStatusWords = map[string][]string{
	"actively_looking":  {"actively looking", "looking for", "job hunting", "searching", "need a job"},
	"open_to_offers":    {"open to offers", "open to", "passively"},
	"casually_browsing": {"browsing", "casually", "just looking"},
}

var salaryOpenWords = []string{"market", "negotiable", "open", "flexible", "competitive", "no hard limit"}

// groundOpportunityFields returns next with every preference change that
// the seeker did not state reverted to prior. CV text (extra_info) is owned
// by the caller.
func groundOpportunityFields(prior, next onboardingChatFields, said seekerText, confirmed map[string]bool) onboardingChatFields {
	out := prior
	out.ExtraInfo = next.ExtraInfo

	keepString := func(field, priorV, nextV string, grounded func(string) bool) string {
		if nextV == priorV || nextV == "" {
			return priorV
		}
		if confirmed[field] || grounded(nextV) {
			return nextV
		}
		return priorV
	}
	keepList := func(field string, priorV, nextV []string, grounded func(string) bool) []string {
		result := append([]string(nil), priorV...)
		for _, v := range nextV {
			if slices.Contains(result, v) {
				continue
			}
			if confirmed[field] || grounded(v) {
				result = append(result, v)
			}
		}
		if len(result) == 0 {
			return nil
		}
		return result
	}

	out.TargetJobTitle = keepString("target_job_title", prior.TargetJobTitle, next.TargetJobTitle, said.statesTitle)
	out.ExperienceLevel = keepString("experience_level", prior.ExperienceLevel, next.ExperienceLevel, said.statesLevel)
	out.JobSearchStatus = keepString("job_search_status", prior.JobSearchStatus, next.JobSearchStatus,
		func(v string) bool { return said.hasAny(searchStatusWords[v]...) })
	out.Country = keepString("country", prior.Country, next.Country, said.namesCountry)
	out.LinkedIn = keepString("linkedin", prior.LinkedIn, next.LinkedIn, func(v string) bool {
		handle := strings.TrimSuffix(v, "/")
		if i := strings.LastIndex(handle, "/"); i >= 0 {
			handle = handle[i+1:]
		}
		if handle == "" {
			return false
		}
		return slices.ContainsFunc(said.clauses, func(c clause) bool {
			return strings.Contains(strings.ToLower(c.raw), strings.ToLower(handle))
		})
	})

	out.PreferredCountries = keepList("preferred_countries", prior.PreferredCountries, next.PreferredCountries, said.namesCountry)
	out.PreferredRegions = keepList("preferred_regions", prior.PreferredRegions, next.PreferredRegions, func(v string) bool {
		return said.hasAny(aliasesOf(allowedRegions, v)...)
	})
	out.PreferredLanguages = keepList("preferred_languages", prior.PreferredLanguages, next.PreferredLanguages, said.has)
	out.PreferredTimezones = keepList("preferred_timezones", prior.PreferredTimezones, next.PreferredTimezones, said.has)
	out.JobTypes = keepList("job_types", prior.JobTypes, next.JobTypes, func(v string) bool {
		return said.hasAny(aliasesOf(allowedJobTypes, v)...)
	})
	out.WorkModes = keepList("work_modes", prior.WorkModes, next.WorkModes, func(v string) bool {
		return said.hasAny(aliasesOf(allowedWorkModes, v)...)
	})

	// Salary moves as one group: grounded by a number the seeker stated, or
	// by open/market wording for an open expectation.
	salaryChanged := !floatPtrEq(prior.SalaryMin, next.SalaryMin) || !floatPtrEq(prior.SalaryMax, next.SalaryMax) ||
		prior.SalaryExpectation != next.SalaryExpectation || prior.Currency != next.Currency
	if salaryChanged && (confirmed["salary"] || salaryGrounded(next, said)) {
		out.SalaryMin, out.SalaryMax = next.SalaryMin, next.SalaryMax
		out.SalaryExpectation, out.Currency = next.SalaryExpectation, next.Currency
	}
	return out
}

func salaryGrounded(f onboardingChatFields, said seekerText) bool {
	if strings.EqualFold(f.Currency, "MKT") {
		return said.hasAny(salaryOpenWords...)
	}
	stated := false
	for _, p := range []*float64{f.SalaryMin, f.SalaryMax} {
		if p == nil {
			continue
		}
		if !said.hasNumber(*p) {
			return false
		}
		stated = true
	}
	if stated {
		return true
	}
	nums := numbersIn(f.SalaryExpectation)
	if len(nums) == 0 {
		return f.SalaryExpectation != "" && said.hasAny(salaryOpenWords...)
	}
	for _, n := range nums {
		if !said.hasNumber(n) {
			return false
		}
	}
	return true
}

// aliasesOf returns every input key that maps to canonical, plus canonical.
func aliasesOf(m map[string]string, canonical string) []string {
	out := []string{canonical}
	for k, v := range m {
		if strings.EqualFold(v, canonical) {
			out = append(out, k)
		}
	}
	return out
}

func floatPtrEq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
