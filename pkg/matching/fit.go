package matching

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// Seeker-side fit rules applied after semantic retrieval. Retrieval finds
// listings that read like the CV; these rules remove the ones a person would
// call obviously wrong for them — on-site in another country, remote only for
// residents elsewhere, in a language they do not work in, or two or more
// seniority levels away — and turn the rest into an honest 0–1 fit score.

// Seniority bands, ordered.
const (
	BandUnknown = -1
	BandIntern  = 0
	BandEntry   = 1
	BandMid     = 2
	BandSenior  = 3
	BandLead    = 4
	BandExec    = 5
)

// SeekerProfile is what the matcher knows about a job seeker beyond their
// embedding. Built from the CV sectioning and stated preferences
// (candidatestore.SeekerProfileFromFields).
type SeekerProfile struct {
	// Titles are the occupations to match: target, current, preferred and
	// recent job titles, most important first.
	Titles   []string
	Industry string
	Skills   []string
	// Band is the seniority band (BandUnknown when the CV says nothing).
	Band  int
	Years int
	// HomeCountry is the ISO-2 country they live in ("" unknown).
	HomeCountry string
	// AcceptCountries are where they accept on-site or hybrid work (always
	// including HomeCountry when known).
	AcceptCountries []string
	// RemoteOnly: they only want remote roles.
	RemoteOnly bool
	// OnsiteOnly: they do not want remote roles (preference "onsite").
	OnsiteOnly bool
	// Manages: their own role leads people (a manager / head title); a
	// listing without management in its title is then a step down.
	Manages bool
	// CurrentTitles are the seeker's target and current titles (a subset of
	// Titles). For a seeker who manages or supervises people they alone are
	// their own occupation: a front office supervisor who started as a
	// receptionist is not a receptionist now.
	CurrentTitles []string
	// Supervises: their own role supervises a shift, desk or crew (a
	// supervisor title, not a manager): a title without management in it
	// is a mild step down, ranked lower like a manager's.
	Supervises bool
	// AcceptBelow / AcceptAbove (> 0): a role one level below / above is a
	// full fit (the empty shortlist's "include roles one level below/above").
	AcceptBelow, AcceptAbove int
	// Languages they work in, ISO 639-1 (empty = English).
	Languages []string
	// LanguagesUnstated is true when they never said which languages they
	// work in: the ones of their country are then not held against them.
	LanguagesUnstated bool
	// Relocate: they say they would move abroad; on-site elsewhere is then
	// not a hard mismatch.
	Relocate bool
	// AvoidCountries are countries whose on-site listings the seeker keeps
	// marking "not for me: wrong location" (FeedbackAvoidCountries), less
	// any they state as home or acceptable. An on-site listing only in them
	// is blocked even for a relocator; remote listings are unaffected.
	AvoidCountries []string
	// EvidenceText is the candidate's real profile/CV text (bio, skills,
	// work and education history, certifications) used only to ground fit
	// explanations and job-text requirement matching. Never used for ranking.
	EvidenceText string
}

// Known reports whether the profile carries enough to apply fit rules.
func (p *SeekerProfile) Known() bool {
	return p != nil && (len(p.Titles) > 0 || p.HomeCountry != "")
}

// JobFacts are the listing fields fit rules read.
type JobFacts struct {
	Title        string
	Country      string // stored country column (any spelling)
	LocationText string
	Remote       bool
	RemoteType   string // remote | hybrid | onsite | ""
	Language     string // ISO 639-1 of the posting text
	// Description (plain or HTML, may be truncated) is read for remote
	// listings' residency limits ("must be based in the UK").
	Description string
	// Employer is the issuing entity ("Nairobi Transit Hotel"); with the
	// description it confirms a title's field when the title is ambiguous.
	Employer string
	// SkillsRequired / SkillsNiceToHave are structured listing skill tags
	// when the source provides them. Used in explanations only.
	SkillsRequired   []string
	SkillsNiceToHave []string
}

// Location outcomes.
const (
	LocationMatch   = "match"
	LocationUnknown = "unknown"
	LocationBlocked = "blocked"
)

// LocationFit says whether the seeker can take the listing where it is.
func LocationFit(p *SeekerProfile, j JobFacts) string {
	place := ParsePlace(j.LocationText)
	if len(place.Countries) == 0 && len(place.Regions) == 0 {
		// No stated location: titles often carry it ("Data Engineer – London",
		// "Support Agent (remote) - Bulgaria").
		fromTitle := parsePlaceInTitle(j.Title)
		place.Countries, place.Regions = fromTitle.Countries, fromTitle.Regions
		place.RemoteWord = place.RemoteWord || fromTitle.RemoteWord
		place.Worldwide = place.Worldwide || fromTitle.Worldwide
	}
	remote := j.Remote || strings.EqualFold(j.RemoteType, "remote") || (place.RemoteWord && !strings.EqualFold(j.RemoteType, "hybrid") && !strings.EqualFold(j.RemoteType, "onsite"))
	// The country column is where the listing is; for a remote listing it is
	// often only the employer's head office, not a residency limit.
	if cc := CountryCode(j.Country); cc != "" && !remote {
		if cc == "US" && usTownNames[strings.ToLower(strings.TrimSpace(j.LocationText))] {
			place.Countries = nil // "Lebanon" in the United States is a town
		}
		place.Countries = appendUnique(place.Countries, cc)
	}
	home := p.HomeCountry
	accepts := func(cc string) bool {
		if cc == home {
			return true
		}
		for _, a := range p.AcceptCountries {
			if a == cc {
				return true
			}
		}
		return false
	}
	if remote && p.OnsiteOnly {
		return LocationBlocked
	}
	if remote {
		if limit := residencyLimit(j.Description); home != "" && len(limit.Countries)+len(limit.Regions) > 0 && !placeHas(limit, home) {
			return LocationBlocked
		}
		if place.Worldwide || (len(place.Countries) == 0 && len(place.Regions) == 0) {
			return LocationMatch
		}
		if home == "" {
			return LocationUnknown
		}
		for _, cc := range place.Countries {
			if cc == home {
				return LocationMatch
			}
		}
		for _, r := range place.Regions {
			if regionHas(r, home) {
				return LocationMatch
			}
		}
		// Remote, but for residents of somewhere else.
		return LocationBlocked
	}
	if p.RemoteOnly {
		return LocationBlocked
	}
	if avoidsAll(p, place.Countries, accepts) {
		return LocationBlocked
	}
	if home == "" && len(p.AcceptCountries) == 0 {
		return LocationUnknown
	}
	if len(place.Countries) == 0 {
		// A region that contains an accepted country ("East Africa").
		for _, r := range place.Regions {
			for _, cc := range append([]string{home}, p.AcceptCountries...) {
				if cc != "" && regionHas(r, cc) {
					return LocationUnknown
				}
			}
		}
		// An on-site listing that never says where it is, or names a place the
		// gazetteer does not know: in this catalogue those are overwhelmingly
		// on-site abroad (unlisted European towns), so only a stated place
		// qualifies; relocators still see them.
		if p.Relocate {
			return LocationUnknown
		}
		return LocationBlocked
	}
	for _, cc := range place.Countries {
		if accepts(cc) {
			return LocationMatch
		}
	}
	if p.Relocate {
		return LocationUnknown
	}
	return LocationBlocked
}

// avoidsAll reports whether an on-site listing's countries are all ones the
// seeker avoids (and none they accept: stated preferences win).
func avoidsAll(p *SeekerProfile, countries []string, accepts func(string) bool) bool {
	if len(p.AvoidCountries) == 0 || len(countries) == 0 {
		return false
	}
	for _, cc := range countries {
		if accepts(cc) {
			return false
		}
		avoided := false
		for _, a := range p.AvoidCountries {
			if a == cc {
				avoided = true
				break
			}
		}
		if !avoided {
			return false
		}
	}
	return true
}

// LanguageFit reports whether the posting's language is one the seeker
// works in. Unknown posting language passes.
func LanguageFit(p *SeekerProfile, j JobFacts) bool {
	// The CV is read in English, so English is always workable.
	stated := func(lang string) bool { return lang == "en" || slices.Contains(p.Languages, lang) }
	// A posting written in the common language of the seeker's home country
	// (Swahili in Kenya) is open to them too: they rarely think to list it. Nor
	// is one in any main language there when they were never asked or skipped
	// the question: they have not said they lack it.
	home := homeLanguages[p.HomeCountry]
	if p.LanguagesUnstated {
		home = slices.Concat(home, locale.WorkLanguages(p.HomeCountry))
	}
	if lang := locale.LanguageCode(j.Language); lang != "" && !stated(lang) && !slices.Contains(home, lang) {
		return false
	}
	// A title that asks for a language ("German-Speaking Support Agent",
	// "Customer Support for Korean Speakers", "Dutch Customer Support") asks
	// for one the seeker says they have; where they live does not show it.
	for _, m := range reTitleLanguage.FindAllStringSubmatch(j.Title, -1) {
		if code, ok := titleLanguages[strings.ToLower(m[1])]; ok && !stated(code) {
			return false
		}
	}
	return true
}

// homeLanguages are the languages nearly everyone in a country works in
// beside English (ISO 3166-1 alpha-2 → ISO 639-1). Only countries where many
// CVs are in English and leave the other language out: elsewhere onboarding
// and the CV name the seeker's languages, and the home country, which may be
// only where they want to work, does not stand in for them.
var homeLanguages = map[string][]string{
	"KE": {"sw"}, "TZ": {"sw"}, "UG": {"sw"}, "RW": {"rw", "fr", "sw"}, "BI": {"rn", "fr", "sw"},
	"CD": {"fr", "sw"}, "ET": {"am"}, "SO": {"so"}, "DJ": {"fr", "so"},
}

var titleLanguages = map[string]string{
	"german": "de", "dutch": "nl", "french": "fr", "spanish": "es", "italian": "it", "portuguese": "pt",
	"polish": "pl", "swedish": "sv", "norwegian": "no", "danish": "da", "finnish": "fi", "czech": "cs",
	"hungarian": "hu", "romanian": "ro", "greek": "el", "turkish": "tr", "russian": "ru", "ukrainian": "uk",
	"arabic": "ar", "hebrew": "he", "japanese": "ja", "korean": "ko", "chinese": "zh", "mandarin": "zh",
	"cantonese": "zh", "hindi": "hi", "thai": "th", "vietnamese": "vi", "indonesian": "id", "bulgarian": "bg",
	"slovak": "sk", "croatian": "hr", "serbian": "sr", "flemish": "nl", "swahili": "sw", "amharic": "am",
}

// reTitleLanguage finds a language a title requires: "<Lang>-speaking",
// "<Lang> speaker(s)", "<Lang> customer/support/sales/native/fluent".
var reTitleLanguage = regexp.MustCompile(`(?i)\b(german|dutch|french|spanish|italian|portuguese|polish|swedish|norwegian|danish|finnish|czech|hungarian|romanian|greek|turkish|russian|ukrainian|arabic|hebrew|japanese|korean|chinese|mandarin|cantonese|hindi|thai|vietnamese|indonesian|bulgarian|slovak|croatian|serbian|flemish|swahili|amharic)(?:[- ]speaking|[- ]speakers?| customer| support| sales| native| fluent| back office| linguist| translator| account| market)\b`)

var (
	reTitleIntern = regexp.MustCompile(`(?i)\b(intern|interns|internship|trainee|traineeship|apprentice|apprenticeship|industrial attachment|attachment|werkstudent|werkstudentin|praktikum|praktikant|praktikantin|ausbildung|azubi|stagiaire|alternance|alternant|working student|graduate programme|graduate program|graduate trainee|national service|nysc)\b`)
	reTitleExec   = regexp.MustCompile(`(?i)\b(director|chief|vp|svp|evp|vice president|cto|ceo|cfo|coo|cmo|cio|ciso|managing partner|general manager|country manager|managing director|executive director)\b`)
	reTitleLead   = regexp.MustCompile(`(?i)\b(head of|head,|head ?teacher|head ?master|head ?mistress|lead|principal|staff (?:software |data |machine learning |ml |site reliability |security |backend |frontend |platform )?(?:engineer|scientist|developer|architect)|senior manager|team lead|teamleiter|leiter|leiterin|supervisor)\b`)
	// Lead-word titles that are not leadership roles.
	reTitleLeadNot = regexp.MustCompile(`(?i)\blead (generation|gen)\b`)
	// Assistant roles to an executive are entry/mid roles, not executive ones.
	reTitleAssistantTo = regexp.MustCompile(`(?i)\b(executive assistant|personal assistant|assistant to|admin(istrative)? assistant)\b`)
	reTitleManager     = regexp.MustCompile(`(?i)\b(manager|managerin)\b`)
	// Manager titles that are individual-contributor or mid roles.
	reTitleICManager = regexp.MustCompile(`(?i)\b(account|accounts|relationship|client|customer success|community|social media|content|campaign|case|property|office|store|shift|project|product|programme|program|portfolio|territory|key account|business development|marketing|brand|events?|assistant|junior)\s+manager\b`)
	reTitleSenior    = regexp.MustCompile(`(?i)\b(senior|sr\.?|experienced|expert)\b`)
	reTitleEntry     = regexp.MustCompile(`(?i)\b(junior|jr\.?|entry[- ]level|entry|graduate|new grad|fresh graduate|assistant)\b`)
)

// TitleBand reads a seniority band off a listing title (BandUnknown when the
// title has no cue).
func TitleBand(title string) int {
	switch {
	case reTitleIntern.MatchString(title):
		return BandIntern
	case reTitleAssistantTo.MatchString(title):
		return BandEntry
	case reTitleExec.MatchString(title):
		return BandExec
	case reTitleLead.MatchString(title) && !reTitleLeadNot.MatchString(title):
		return BandLead
	case reTitleSenior.MatchString(title):
		if reTitleManager.MatchString(title) && !reTitleICManager.MatchString(title) {
			return BandLead // "Senior HR Manager"
		}
		return BandSenior
	case reTitleEntry.MatchString(title):
		return BandEntry
	case reTitleManager.MatchString(title) && !reTitleICManager.MatchString(title):
		return BandLead
	case reTitleProfession.MatchString(title), reTitleSiteSenior.MatchString(title):
		// Counsel / advocate roles need admission and practice: senior to a
		// paralegal or clerk, a peer for a practising lawyer. A clerk of
		// works supervises a construction site for the client.
		return BandSenior
	}
	return BandUnknown
}

var (
	// Titles of support roles: entry level wherever they appear.
	reTitleSupport = regexp.MustCompile(`(?i)\b(receptionist|front desk|clerk|assisting|cashier|attendant|messenger|office assistant|data entry|turn ?boy|helper)\b`)
	// Senior site roles whose title holds a support noun ("Clerk of Works").
	reTitleSiteSenior = regexp.MustCompile(`(?i)\bclerk of (?:the )?works?\b`)
	// Management nouns: a role that leads people or a function.
	reTitleManagement = regexp.MustCompile(`(?i)\b(manager|managerin|head|head ?teacher|head ?master|head ?mistress|lead|director|chief|controller|supervisor|principal|partner|superintendent|foreman|matron|in-charge|in charge)\b`)
	reTitleProfession = regexp.MustCompile(`(?i)\b(counsel|advocate|attorney|solicitor|barrister|lawyer)\b`)
	// reSupervisor: a supervisor leads a shift or crew, not a function; the
	// word alone does not make a seeker a manager (ManagesPeople).
	reSupervisor = regexp.MustCompile(`(?i)\bsupervisors?\b`)
)

// ManagesPeople reports whether a seeker's own title leads people or a
// function ("Regional Sales Manager", "Head of HR", "Headteacher"): a lead-
// or executive-band title with a management noun other than "supervisor".
// Technical leads without one ("Staff Software Engineer") do not.
func ManagesPeople(title string) bool {
	t := reSupervisor.ReplaceAllString(title, " ")
	return TitleBand(t) >= BandLead && reTitleManagement.MatchString(t)
}

// supportNouns returns the support-role nouns a title names ("receptionist",
// "front desk"), lower-cased; a clerk of works is not a support role.
func supportNouns(title string) []string {
	t := reTitleSiteSenior.ReplaceAllString(title, " ")
	ms := reTitleSupport.FindAllString(t, -1)
	for i := range ms {
		ms[i] = strings.Join(strings.Fields(strings.ToLower(ms[i])), " ")
	}
	return ms
}

// SupervisesPeople reports whether a seeker's own title supervises a shift,
// desk or crew ("Front Office Supervisor") without managing a function.
func SupervisesPeople(title string) bool {
	return reSupervisor.MatchString(title) && !ManagesPeople(title)
}

// supportEntry reports whether a title with no explicit seniority cue is an
// entry-level support role for this seeker: it names a support occupation
// ("Receptionist", "Accounts Clerk") that is not the seeker's own (a
// receptionist of six years is a receptionist) and is not listed beside
// their own occupation ("Driver cum Messenger" for a driver).
func supportEntry(p *SeekerProfile, seekerTitle, title string) bool {
	nouns := supportNouns(title)
	if len(nouns) == 0 {
		return false
	}
	own := strings.ToLower(strings.Join(ownTitles(p, seekerTitle), " | "))
	for _, n := range nouns {
		if strings.Contains(own, n) {
			return false
		}
	}
	// "Assisting" only grades an occupation ("Assisting Accountant").
	if !onlySupportModifiers(nouns) {
		for _, t := range ownTitles(p, seekerTitle) {
			if noun := occupationNoun(t); noun != "" && containsWord(title, noun) {
				return false
			}
		}
	}
	return true
}

// ownTitles are the titles that count as the seeker's own occupation. For
// most seekers that is every title they gave or held (target, current,
// preferred, recent history): an accountant who lists cashier roles, or an
// office administrator who was a receptionist, still does that work. For a
// seeker who manages or supervises people it is only their target and
// current titles (CurrentTitles): a front office supervisor who started as
// a receptionist is a supervisor now.
func ownTitles(p *SeekerProfile, seekerTitle string) []string {
	if p.Manages || p.Supervises {
		if len(p.CurrentTitles) > 0 {
			return p.CurrentTitles
		}
		if len(p.Titles) > 0 {
			return p.Titles[:min(2, len(p.Titles))]
		}
		return []string{seekerTitle}
	}
	return append(append([]string{}, p.Titles...), seekerTitle)
}

// supportModifiers are support words that grade an occupation rather than
// name another one.
var supportModifiers = map[string]bool{"assisting": true, "helper": true}

func onlySupportModifiers(nouns []string) bool {
	for _, n := range nouns {
		if !supportModifiers[n] {
			return false
		}
	}
	return true
}

// genericRoleNouns name a grade or a relation, not an occupation.
var genericRoleNouns = map[string]bool{
	"officer": true, "manager": true, "supervisor": true, "assistant": true, "executive": true,
	"lead": true, "head": true, "staff": true, "specialist": true, "coordinator": true,
	"associate": true, "consultant": true, "representative": true, "agent": true,
}

// occupationNoun is the last word of a title when it names an occupation
// ("Long Haul Truck Driver" → "driver"); "" for a grade ("Finance Officer").
func occupationNoun(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) })
	if len(words) == 0 || genericRoleNouns[words[len(words)-1]] {
		return ""
	}
	return words[len(words)-1]
}

func containsWord(title, word string) bool {
	for _, w := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if w == word {
			return true
		}
	}
	return false
}

// sameTitle: two titles that read the same once case, punctuation and
// spacing are ignored.
func sameTitle(a, b string) bool {
	norm := func(s string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
	}
	na := norm(a)
	return na != "" && na == norm(b)
}

// SeniorityGap is listing band minus seeker band (0 when either is unknown).
// The seeker's first title stands in for the one closest to the listing.
func SeniorityGap(p *SeekerProfile, j JobFacts) int {
	seekerTitle := ""
	if len(p.Titles) > 0 {
		seekerTitle = p.Titles[0]
	}
	gap, _ := seniorityGap(p, seekerTitle, j)
	return gap
}

// seniorityGap also reports whether the gap is a manager's or supervisor's
// step down to an individual-contributor role (always exactly -1).
func seniorityGap(p *SeekerProfile, seekerTitle string, j JobFacts) (int, bool) {
	if p.Band == BandUnknown {
		return 0, false
	}
	// Their own title: the band a title implies is not a level away from
	// someone who holds it (a clerk of works of ten years).
	for _, own := range ownTitles(p, seekerTitle) {
		if sameTitle(own, j.Title) {
			return 0, false
		}
	}
	leads := (p.Manages || p.Supervises) && !reTitleManagement.MatchString(j.Title)
	b := TitleBand(j.Title)
	if b == BandUnknown {
		// Only ever used to find a role too junior for the seeker, never to
		// raise one out of reach ("Nursing Officer" is a graduate grade).
		switch {
		case supportEntry(p, seekerTitle, j.Title):
			b = BandEntry
		case leads:
			// An individual-contributor title with no level of its own
			// ("Sales Executive", "Accountant") is one level below a
			// manager or supervisor.
			return stepDown(p)
		default:
			return 0, false
		}
	}
	gap := b - p.Band
	if gap < 0 && leads && b >= BandEntry {
		// A manager or supervisor stepping down to a title without
		// management in it is ranked lower (StepDownFactor), however the
		// title is worded ("Receptionist", "Junior Front Office Agent"):
		//   - supervisors: to any entry-level or higher title;
		//   - managers and executives: within two bands; further is
		//     another career stage (a finance manager and "Junior
		//     Accountant" or "Accounts Clerk") and blocks.
		// A one-level gap to a mid or senior title keeps the ordinary
		// one-level factor. Internships stay out of reach.
		switch {
		case gap == -1 && b > BandEntry:
			return widenGap(p, gap), false
		case p.Supervises && !p.Manages, gap >= -2:
			return stepDown(p)
		default:
			return gap, false
		}
	}
	// An entry-level support role for someone five or more years in is a
	// step back, not a match.
	if b <= BandEntry && p.Years >= 5 && gap == -1 {
		gap = -2
	}
	return widenGap(p, gap), false
}

// stepDown is a manager's or supervisor's step down to an individual-
// contributor role: one level below them, ranked lower (step), or a full
// fit when they chose to include roles one level below.
func stepDown(p *SeekerProfile) (int, bool) {
	if g := widenGap(p, -1); g != -1 {
		return g, false
	}
	return -1, true
}

// widenGap applies the seeker's chosen seniority widening to a band gap:
// "include roles one level below/above" makes a one-level gap a full fit.
// Two levels stay blocked; the widening never reaches further than it says.
func widenGap(p *SeekerProfile, gap int) int {
	switch {
	case gap == -1 && p.AcceptBelow > 0:
		return 0
	case gap == 1 && p.AcceptAbove > 0:
		return 0
	}
	return gap
}

// reYearsRequired finds an experience requirement: "3+ years of experience",
// "2-4 years' experience", "minimum of 5 years relevant experience".
var reYearsRequired = regexp.MustCompile(`(?i)\b(\d{1,2})\)?\s*(\+|plus)?\s*(?:(?:-|–|to)\s*\(?(\d{1,2})\)?\s*)?\+?\s*years?['’]?\s+(?:of\s+)?(?:[\pL-]+\s+){0,3}?(?:experience|exp\b)`)

// reNumberWord spells out small numbers so "two (2) years" and "three
// years" read like "2 years".
var reNumberWord = regexp.MustCompile(`(?i)\b(one|two|three|four|five|six|seven|eight|nine|ten)\b(\s*\(\d{1,2}\))?`)

var numberWords = map[string]string{"one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9", "ten": "10"}

// requiredYears returns the smallest experience requirement a listing states
// (company copy such as "20 years of experience in the market" is larger than
// the requirement, so the minimum is the requirement). ranged is true when it
// is an explicit range ("2-4 years").
func requiredYears(desc string) (lo, hi int, ranged, ok bool) {
	if desc == "" {
		return 0, 0, false, false
	}
	text := reTagStrip.ReplaceAllString(desc, " ")
	text = reNumberWord.ReplaceAllStringFunc(text, func(w string) string {
		return numberWords[strings.ToLower(reNumberWord.FindStringSubmatch(w)[1])]
	})
	for _, m := range reYearsRequired.FindAllStringSubmatch(text, 8) {
		if reAgeWords.MatchString(m[0]) {
			continue // "18 years old with experience"
		}
		l, _ := strconv.Atoi(m[1])
		h, r := l, false
		if m[3] != "" {
			h, _ = strconv.Atoi(m[3])
			r = m[2] == ""
		}
		if l > 25 || h < l {
			continue
		}
		if !ok || l < lo {
			lo, hi, ranged, ok = l, h, r, true
		}
	}
	return lo, hi, ranged, ok
}

var reAgeWords = regexp.MustCompile(`(?i)\b(old|of age|aged)\b`)

// bandYears is the experience a band implies when the CV gives no years.
var bandYears = map[int]int{BandIntern: 0, BandEntry: 1, BandMid: 3, BandSenior: 6, BandLead: 10, BandExec: 15}

// experienceGap compares a listing's stated experience requirement with the
// seeker's years, as a band gap: +2 when it asks for far more than they have
// (or 3+ years from a graduate), +1 for a near miss (2 years from a
// graduate), -2 when an experienced
// seeker is far over an explicit range ("1-2 years"); 0 when it fits or
// either side is unknown. "5+ years" is a minimum, never a cap.
func experienceGap(p *SeekerProfile, desc string) int {
	lo, hi, ranged, ok := requiredYears(desc)
	if !ok {
		return 0
	}
	years := p.Years
	if years <= 0 {
		y, known := bandYears[p.Band]
		if !known {
			return 0
		}
		years = y
	}
	entry := p.Band != BandUnknown && p.Band <= BandEntry
	switch {
	// An entry-level seeker against "2 years" is a near miss (ranked down);
	// three or more is out of reach unless they already have that many.
	case lo >= years+3 || (entry && lo >= 3 && lo > years):
		return 2
	case lo > years || (entry && lo >= 1):
		return 1
	case ranged && p.Band >= BandMid && hi+4 <= years:
		return -2
	}
	return 0
}

// FitInput is one retrieved listing with its similarity signals.
type FitInput struct {
	Job JobFacts
	// Semantic is the raw cosine similarity of the seeker's profile vector and
	// the listing's vector (-1..1).
	Semantic float64
	// Title is the best raw cosine similarity between one of the seeker's
	// titles and the listing title (-1..1); NaN-free, 0 when not computed.
	Title float64
	// HasTitle is true when Title was computed.
	HasTitle bool
	// SeekerTitle is the seeker title closest to the listing title ("" when
	// unknown; the first title then stands in).
	SeekerTitle string
}

// FitResult is the verdict for one listing.
type FitResult struct {
	Score   float64
	Blocked bool
	// Reason names the rule that blocked it ("location", "language",
	// "seniority", "occupation").
	Reason   string
	Location string
	Gap      int
	// The similarity signals the score was computed from.
	Semantic float64
	Title    float64
	HasTitle bool
	// Why is the one-line reason shown with the match ("Matches your 9
	// years as ICU Nurse · Nairobi, Kenya · Senior"); empty when blocked.
	Why string
}

// FitCalibration maps raw similarities to the 0–1 fit users see. The anchors
// are measured by tests/eval/matching (stawi-embed): Semantic and Title
// similarities at which a judged match is unlikely (Lo) and near certain (Hi).
type FitCalibration struct {
	SemanticLo, SemanticHi float64
	TitleLo, TitleHi       float64
	// TitleFloor: below this title similarity the listing is a different
	// occupation and is dropped.
	TitleFloor float64
	// ShowFloor is the least fit a seeker is shown: a match is written only
	// at or above it, whatever MATCHING_MIN_SCORE allows.
	ShowFloor float64
}

// DefaultFitCalibration is measured on the 2026-11 catalogue snapshot.
func DefaultFitCalibration() FitCalibration {
	return FitCalibration{SemanticLo: 0.40, SemanticHi: 0.62, TitleLo: 0.70, TitleHi: 0.92, TitleFloor: 0.70, ShowFloor: 0.70}
}

func ramp(x, lo, hi float64) float64 {
	if hi <= lo {
		return 0
	}
	v := (x - lo) / (hi - lo)
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}

// OneLevelFactor scales the fit of a listing one level from the seeker (or
// a near miss on its stated experience).
const OneLevelFactor = 0.85

// StepDownFactor scales the fit of an individual-contributor role for a
// seeker who manages or supervises people. It is steeper than a one-level
// gap: only a strong title and profile match ("Sales Executive" for a sales
// manager) stays above the show floor; a weak one ("Accountant" for a
// finance manager) falls under it. Measured by tests/eval/matching.
const StepDownFactor = 0.78

// Fit applies the seeker rules to one listing and scores it.
func Fit(p *SeekerProfile, in FitInput, cal FitCalibration) FitResult {
	r := FitResult{Location: LocationUnknown, Semantic: in.Semantic, Title: in.Title, HasTitle: in.HasTitle}
	stepDown := false
	if p.Known() {
		r.Location = LocationFit(p, in.Job)
		if r.Location == LocationBlocked {
			return FitResult{Blocked: true, Reason: "location", Location: r.Location}
		}
		if !LanguageFit(p, in.Job) {
			return FitResult{Blocked: true, Reason: "language", Location: r.Location}
		}
		seekerTitle := in.SeekerTitle
		if seekerTitle == "" && len(p.Titles) > 0 {
			seekerTitle = p.Titles[0]
		}
		r.Gap, stepDown = seniorityGap(p, seekerTitle, in.Job)
		if r.Gap <= -2 || r.Gap >= 2 {
			return FitResult{Blocked: true, Reason: "seniority", Location: r.Location, Gap: r.Gap}
		}
		if r.Gap == 0 {
			r.Gap = widenGap(p, experienceGap(p, in.Job.Description))
			if r.Gap <= -2 || r.Gap >= 2 {
				return FitResult{Blocked: true, Reason: "seniority", Location: r.Location, Gap: r.Gap}
			}
		}
		if in.HasTitle && in.Title < cal.TitleFloor {
			return FitResult{Blocked: true, Reason: "occupation", Location: r.Location, Gap: r.Gap}
		}
		// The closest seeker title and the listing name different fields
		// ("Legal Clerk" vs "Accounts Clerk"): another occupation.
		if in.SeekerTitle != "" && !sameOccupationField(in.SeekerTitle, in.Job.Title) {
			return FitResult{Blocked: true, Reason: "occupation", Location: r.Location, Gap: r.Gap}
		}
		// "Guest Relations" or "Front Office" at a property consultancy, a
		// bank or a dairy is not hotel work: a hospitality seeker's match on
		// those words alone needs the listing to be about accommodation.
		if in.SeekerTitle != "" && hospitalityUnconfirmed(p, in.SeekerTitle, in.Job) {
			return FitResult{Blocked: true, Reason: "occupation", Location: r.Location, Gap: r.Gap}
		}
	}
	sem := ramp(in.Semantic, cal.SemanticLo, cal.SemanticHi)
	fit := sem
	if in.HasTitle {
		fit = 0.5*ramp(in.Title, cal.TitleLo, cal.TitleHi) + 0.5*sem
	}
	switch {
	case stepDown:
		fit *= StepDownFactor
	case r.Gap != 0:
		fit *= OneLevelFactor
	}
	if r.Location == LocationUnknown && p.Known() {
		fit *= 0.9
	}
	r.Score = fit
	if p.Known() {
		r.Why = matchWhy(p, in, r)
	}
	return r
}

var bandLabels = map[int]string{BandIntern: "Internship", BandEntry: "Entry level", BandMid: "Mid level", BandSenior: "Senior", BandLead: "Lead", BandExec: "Executive"}

// matchWhy explains a match from what the rules established: the seeker's
// own title and experience, where the role is, and its level. Only facts the
// matcher read are stated.
func matchWhy(p *SeekerProfile, in FitInput, r FitResult) string {
	var parts []string
	title := in.SeekerTitle
	if title == "" && len(p.Titles) > 0 {
		title = p.Titles[0]
	}
	switch {
	case title != "" && p.Years > 0:
		parts = append(parts, "Matches your "+itoa(p.Years)+" "+plural(p.Years, "year", "years")+" as "+title)
	case title != "":
		parts = append(parts, "Matches your experience as "+title)
	}
	if loc := locationLabel(p, in.Job, r.Location); loc != "" {
		parts = append(parts, loc)
	}
	band := TitleBand(in.Job.Title)
	if band == BandUnknown {
		band = p.Band
	}
	if l, ok := bandLabels[band]; ok {
		parts = append(parts, l)
	}
	return strings.Join(parts, " · ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// locationLabel is where the role is, as a person reads it: "Nairobi,
// Kenya", "Remote, open to Kenya", "Remote".
func locationLabel(p *SeekerProfile, j JobFacts, outcome string) string {
	remote := j.Remote || strings.EqualFold(j.RemoteType, "remote")
	if remote {
		if outcome == LocationMatch && p.HomeCountry != "" {
			if name := CountryName(p.HomeCountry); name != "" {
				return "Remote, open to " + name
			}
		}
		return "Remote"
	}
	var segs []string
	seen := map[string]bool{}
	for _, seg := range strings.Split(j.LocationText, ",") {
		seg = strings.TrimSpace(seg)
		k := strings.ToLower(seg)
		if seg == "" || seen[k] || (len(seg) == 2 && strings.ToUpper(seg) == seg) {
			continue
		}
		seen[k] = true
		segs = append(segs, seg)
		if len(segs) == 2 {
			break
		}
	}
	if len(segs) > 0 {
		return strings.Join(segs, ", ")
	}
	return CountryName(CountryCode(j.Country))
}

// reResidency finds where a remote listing's applicants must live or be
// allowed to work: "must be based in the UK", "candidates located in
// Germany", "authorized to work in the United States", "US citizens only".
var reResidency = regexp.MustCompile(`(?i)(?:must|should|need to|required to)\s+(?:be\s+)?(?:currently\s+)?(?:based|located|residing|living|resident)\s+in\s+(?:the\s+)?([\pL ,&-]{2,60})|(?:candidates|applicants)\s+(?:must\s+be\s+)?(?:based|located|residing)\s+in\s+(?:the\s+)?([\pL ,&-]{2,60})|(?:authori[sz]ed|eligible|right)\s+to\s+work\s+in\s+(?:the\s+)?([\pL ,&-]{2,40})|\b(US|U\.S\.|UK|EU)\s+(?:citizens?|residents?)\b|(?:open|available)\s+(?:only\s+)?to\s+(?:candidates|residents|applicants)\s+(?:in|of|from)\s+(?:the\s+)?([\pL ,&-]{2,60})`)

// residencyLimit returns the places a remote listing's description limits
// applicants to (empty when it states none).
func residencyLimit(desc string) Place {
	var out Place
	if desc == "" {
		return out
	}
	text := reTagStrip.ReplaceAllString(desc, " ")
	for _, m := range reResidency.FindAllStringSubmatch(text, 4) {
		for _, g := range m[1:] {
			if strings.TrimSpace(g) == "" {
				continue
			}
			p := ParsePlace(g)
			for _, cc := range p.Countries {
				out.Countries = appendUnique(out.Countries, cc)
			}
			for _, r := range p.Regions {
				out.Regions = appendUnique(out.Regions, r)
			}
		}
	}
	return out
}

var reTagStrip = regexp.MustCompile(`<[^>]+>`)

func placeHas(p Place, cc string) bool {
	for _, c := range p.Countries {
		if c == cc {
			return true
		}
	}
	for _, r := range p.Regions {
		if regionHas(r, cc) {
			return true
		}
	}
	return false
}

func appendUnique(xs []string, x string) []string {
	for _, v := range xs {
		if v == x {
			return xs
		}
	}
	return append(xs, x)
}

// SeekerQueryInstruction is the Qwen3-Embedding task instruction for the
// seeker side of matching (docs/ai.md: queries carry an instruction,
// documents none). One instruction for every seeker query of the index.
const SeekerQueryInstruction = "Instruct: Given a job seeker's profile, retrieve job postings for the same occupation and level\nQuery: "

var bandNames = map[int]string{BandIntern: "intern", BandEntry: "entry-level", BandMid: "mid-level", BandSenior: "senior", BandLead: "lead", BandExec: "executive"}

// QueryText is the text embedded for the seeker: occupation first, then
// level, field and skills. Boilerplate and contact details stay out of it so
// the vector is about the work.
func (p *SeekerProfile) QueryText() string {
	if p == nil || len(p.Titles) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(SeekerQueryInstruction)
	b.WriteString(p.Titles[0])
	if n, ok := bandNames[p.Band]; ok {
		b.WriteString(" (" + n)
		if p.Years > 0 {
			b.WriteString(", " + itoa(p.Years) + " years")
		}
		b.WriteString(")")
	}
	b.WriteString(". ")
	if len(p.Titles) > 1 {
		b.WriteString("Roles: " + strings.Join(p.Titles[1:], "; ") + ". ")
	}
	if p.Industry != "" {
		b.WriteString("Field: " + p.Industry + ". ")
	}
	if len(p.Skills) > 0 {
		b.WriteString("Skills: " + strings.Join(p.Skills, ", ") + ".")
	}
	return strings.TrimSpace(b.String())
}

func itoa(n int) string { return strconv.Itoa(n) }

// occupationDomains are the fields a title's own words place it in. Two
// titles that share a role noun ("Legal Clerk", "Accounts Clerk") but sit in
// different fields are different occupations; a title naming no field says
// nothing. Bit i of a domainSet is occupationDomains[i].
var occupationDomains = []struct {
	name string
	re   *regexp.Regexp
}{
	{"legal", regexp.MustCompile(`(?i)\b(legal|law|paralegal|litigation|conveyancing|counsel|advocate|attorney|solicitor|lawyer|compliance)\b`)},
	{"finance", regexp.MustCompile(`(?i)\b(account|accounts|accounting|accountant|finance|financial|audit|auditor|tax|payroll|credit|treasury|bookkeep\w*)\b`)},
	{"health", regexp.MustCompile(`(?i)\b(nurse|nursing|clinical|clinic|medical|health|midwi\w+|pharmac\w+|hospital|patient)\b`)},
	{"hospitality", regexp.MustCompile(`(?i)\b(hotel|front office|guest|reservations|housekeeping|restaurant|chef|cook|waiter|waitress|bar(tender)?|hospitality|concierge)\b`)},
	{"transport", regexp.MustCompile(`(?i)\b(driver|truck|lorry|bus|van|fleet|haulage|courier|dispatch(er)?|rider|chauffeur|logistics)\b`)},
	{"software", regexp.MustCompile(`(?i)\b(software|developer|frontend|front-end|backend|back-end|full ?stack|devops|sre|mobile|android|ios|programmer)\b`)},
	{"data", regexp.MustCompile(`(?i)\b(data|analytics|bi|business intelligence|statistic\w*|insights)\b`)},
	{"sales", regexp.MustCompile(`(?i)\b(sales|business development|account executive|key account|territory|merchandis\w+)\b`)},
	{"marketing", regexp.MustCompile(`(?i)\b(marketing|brand|seo|content|social media|communications|pr)\b`)},
	{"hr", regexp.MustCompile(`(?i)\b(hr|human resources?|people|talent|recruit\w*|payroll)\b`)},
	{"education", regexp.MustCompile(`(?i)\b(teacher|head ?teacher|tutor|lecturer|teaching|school|education|instructor|ecd|ecde|early childhood|day ?care|nursery|creche|childcare|child care)\b`)},
	{"procurement", regexp.MustCompile(`(?i)\b(procurement|purchasing|buyer|sourcing|supply chain|stores|inventory|logistics)\b`)},
	{"electrical", regexp.MustCompile(`(?i)\b(electrician|electrical|solar|pv|wireman)\b`)},
	{"design", regexp.MustCompile(`(?i)\b(designer|design|ux|ui|graphic|creative)\b`)},
}

type domainSet uint32

func domainBit(name string) domainSet {
	for i, d := range occupationDomains {
		if d.name == name {
			return 1 << i
		}
	}
	panic("matching: unknown occupation domain " + name)
}

var (
	domFinance   = domainBit("finance")
	domSales     = domainBit("sales")
	domHealth    = domainBit("health")
	domEducation = domainBit("education")
	domTransport = domainBit("transport")
	// adjacentDomains are fields whose roles overlap enough that a title in
	// one is not another occupation for a seeker in the other ("Data
	// Engineer" and "Backend Developer").
	adjacentDomains = map[domainSet]domainSet{
		domainBit("data"):     domainBit("software"),
		domainBit("software"): domainBit("data"),
	}
)

var (
	// reSalesAccount: "account" in a sales title is a client, not bookkeeping.
	reSalesAccount = regexp.MustCompile(`(?i)\b(key account|account executive|account manager|accounts? director)\b`)
	reAccountant   = regexp.MustCompile(`(?i)\b(accountant|accounting)\b`)
	// A caregiver is health work, except in early-childhood care.
	reCaregiver = regexp.MustCompile(`(?i)\bcare ?givers?\b`)
)

// domainCacheSize bounds the per-title domain cache: listing and seeker
// titles repeat heavily across a fan-out, and each miss runs every domain
// regexp.
const domainCacheSize = 8192

var domainCache = func() *lru.Cache[string, domainSet] {
	c, err := lru.New[string, domainSet](domainCacheSize)
	if err != nil {
		panic(err) // only for a non-positive size
	}
	return c
}()

func domainsOf(title string) domainSet {
	if d, ok := domainCache.Get(title); ok {
		return d
	}
	d := computeDomains(title)
	domainCache.Add(title, d)
	return d
}

func computeDomains(title string) domainSet {
	var out domainSet
	for i, d := range occupationDomains {
		if d.re.MatchString(title) {
			out |= 1 << i
		}
	}
	if out&domFinance != 0 && reSalesAccount.MatchString(title) && !reAccountant.MatchString(title) {
		out = out&^domFinance | domSales
	}
	if reCaregiver.MatchString(title) && out&domEducation == 0 {
		out |= domHealth
	}
	return out
}

var (
	domHospitality = domainBit("hospitality")
	// reHospitalityAmbiguous are hospitality title words other trades use
	// too: guest relations (events, property, hospitals), front office
	// (banks, law firms), reservations (airlines, clinics), concierge
	// (property).
	reHospitalityAmbiguous = regexp.MustCompile(`(?i)\b(guests?|front office|reservations?|concierge)\b`)
	// reHospitalityIndustry: a seeker's stated industry that is hotel work.
	reHospitalityIndustry = regexp.MustCompile(`(?i)\b(hospitality|hotels?|lodging)\b`)
	// reHospitalityVenue: a place people stay or eat (English, French
	// accents, Swahili).
	reHospitalityVenue = regexp.MustCompile(`(?i)\b(h[oôó]tel(?:s|es|i)?|motels?|lodges?|resorts?|guest ?houses?|inns?|hostels?|camps?|safari|villas?|restaurants?|mgahawa|nyumba ya wageni)\b`)
	// reHospitalityGuest: what is done for guests there.
	reHospitalityGuest = regexp.MustCompile(`(?i)\b(guests?|rooms?|room service|check-?ins?|check-?outs?|housekeeping|accommodation|occupancy|night audit|food (?:and|&) beverage|f ?& ?b|bookings?|r[eé]servations?|chambres?|h[ée]bergement|wageni|malazi|vyumba|chumba)\b`)
	// reHospitalityStrong: phrases only hotel work uses; two distinct ones
	// confirm it without a venue word.
	reHospitalityStrong = regexp.MustCompile(`(?i)\b(in-house guests|guests['’]? stay|housekeeping|night audit|room service|room division|rooms division|occupancy|food (?:and|&) beverage|front office operations|opera pms|wageni)\b`)
	// reHotelBrand: hotel groups and brands an employer name may carry
	// without the word "hotel". Brands that are also ordinary names
	// ("Heritage" banks, "Protea" chemicals, "Pullman" buses)
	// are left out: with a venue word ("Heritage Hotels") the venue already
	// confirms it.
	reHotelBrand = regexp.MustCompile(`(?i)\b(serena|hilton|radisson|marriott|sarova|kempinski|fairmont|hyatt|sheraton|m[oö]venpick|best western|ibis|novotel|four points|golden tulip|tamarind|accor|sofitel|mgallery|swiss[oô]tel|intercontinental|holiday inn|crowne plaza|park inn|southern sun|tsogo sun|sun international|pride ?inn|dusit)\b`)
	// reNonHotelEmployer: employers whose front office, reservations or
	// guest relations are never hotel work, whatever the description says.
	reNonHotelEmployer = regexp.MustCompile(`(?i)\b(airways|airlines?|bank|banking|hospitals?|insurance|assurance)\b`)
)

// minContextWords: a description shorter than this says too little to
// confirm or deny a field.
const minContextWords = 40

// seekerInHospitality: the seeker's own title is hotel work once the
// ambiguous words are gone ("Hotel Front Office Supervisor", "Chef de
// Partie"), or their stated industry is hotels (hospitality, lodging) and
// their own title is an ambiguous hospitality one. A bank's front office
// officer, a hospital's guest relations officer, or a travel, catering or
// food-and-beverage seeker is not.
func seekerInHospitality(p *SeekerProfile, seekerTitle string) bool {
	// Their current work only: a former hotel receptionist who is now a
	// bank's front office officer is not a hotel seeker.
	titles := currentTitles(p, seekerTitle)
	for _, t := range titles {
		if domainsOf(reHospitalityAmbiguous.ReplaceAllString(t, " "))&domHospitality != 0 {
			return true
		}
	}
	// A hospitality industry counts only for a seeker whose own title is
	// an ambiguous hospitality one ("Front Office Supervisor" at a resort).
	if p == nil || !reHospitalityIndustry.MatchString(p.Industry) {
		return false
	}
	for _, t := range titles {
		if reHospitalityAmbiguous.MatchString(t) {
			return true
		}
	}
	return false
}

// currentTitles are the seeker's target and current titles
// (CurrentTitles), else their first title, else the given one.
func currentTitles(p *SeekerProfile, seekerTitle string) []string {
	switch {
	case p != nil && len(p.CurrentTitles) > 0:
		return p.CurrentTitles
	case p != nil && len(p.Titles) > 0:
		return p.Titles[:1]
	}
	return []string{seekerTitle}
}

// Function words that tell text in another language from English when a
// listing carries no language. otherWords holds none that is also an English
// word, a common abbreviation or part of a place name ("van", "per", "los"): a terse English ad
// ("Waiter wanted. Good pay. Call today.") has no function words at all, and
// must not read as foreign for that.
var (
	englishWords = wordSet("the and of to with for in is our you")
	otherWords   = wordSet(
		// French
		"le la les des du et pour avec une est dans nous vous",
		// Swahili
		"na wa ya kwa katika ni za kazi kuhusu kama",
		// Spanish and Portuguese
		"una con para por del que y nuestro nuestra buscamos das em um uma não nós você nosso nossa vaga",
		// German and Dutch
		"der das und mit für sie wir ein eine einen dem zu bei auf unser unsere het een voor zijn wij je bij naar",
		// Italian, Romanian
		"il gli di che della nel sono siamo cerchiamo și pentru este sau",
		// Polish, Czech
		"oraz dla jest się nie praca pracy jsme nebo práce",
		// Nordic languages
		"og och att med för til som på vi søger söker",
		// Turkish, Indonesian, Vietnamese
		"ve için bir olan yang untuk dengan di akan của và cho các",
	)
)

func wordSet(lists ...string) map[string]bool {
	set := map[string]bool{}
	for _, l := range lists {
		for _, w := range strings.Fields(l) {
			set[w] = true
		}
	}
	return set
}

// notEnglish reports whether text shows it is in a language other than
// English: more function words of other languages than English ones (and
// more than a stray one), or mostly words in another script.
func notEnglish(text string) bool {
	var en, other, words, script int
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsMark(r) }) {
		words++
		switch {
		case englishWords[w]:
			en++
		case otherWords[w]:
			other++
		case strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) }) >= 0:
			script++
		}
	}
	return (other > 1 && other > en) || script*2 > words
}

// hospitalityConfirmed: the listing is about a place people stay or eat —
// a venue word and something done for its guests, two distinct hotel-only
// phrases, or a venue or hotel brand in the employer's name. One stray word
// does not confirm it: "check-in" (airlines), "hotel loans" (banks),
// "rooms for admission" (hospitals).
func hospitalityConfirmed(desc, employer string) bool {
	if reHospitalityVenue.MatchString(employer) || reHotelBrand.MatchString(employer) {
		return true
	}
	if reHospitalityVenue.MatchString(desc) && reHospitalityGuest.MatchString(desc) {
		return true
	}
	seen := map[string]bool{}
	for _, m := range reHospitalityStrong.FindAllString(desc, -1) {
		seen[strings.ToLower(m)] = true
	}
	return len(seen) >= 2
}

// hospitalityUnconfirmed reports whether a hotel-work seeker's match on a
// listing rests only on ambiguous hospitality words that the listing does
// not back up: it shares no other field with the seeker's closest title,
// its title is hospitality only through those words, and neither its
// description nor its employer is about accommodation or food service. A
// listing that says too little (under minContextWords) or is not in English
// keeps the benefit of the doubt.
func hospitalityUnconfirmed(p *SeekerProfile, seekerTitle string, j JobFacts) bool {
	jd := domainsOf(j.Title)
	if jd&domHospitality == 0 || jd&^domHospitality&domainsOf(seekerTitle) != 0 || !seekerInHospitality(p, seekerTitle) {
		return false
	}
	if domainsOf(reHospitalityAmbiguous.ReplaceAllString(j.Title, " "))&domHospitality != 0 {
		return false // the title names hotel work itself ("Hotel Receptionist")
	}
	if reHospitalityVenue.MatchString(j.Employer) || reHotelBrand.MatchString(j.Employer) {
		return false // the employer is a hotel ("Bank Hotel Nairobi")
	}
	if reNonHotelEmployer.MatchString(j.Employer) {
		return true // an airline's, bank's, hospital's or insurer's front office
	}
	if lang := strings.ToLower(strings.TrimSpace(j.Language)); lang != "" && lang != "en" {
		return false
	}
	desc := reTagStrip.ReplaceAllString(j.Description, " ")
	desc = strings.TrimPrefix(strings.TrimSpace(desc), j.Title)
	if len(strings.Fields(desc)) < minContextWords || (j.Language == "" && notEnglish(desc)) {
		return false
	}
	return !hospitalityConfirmed(desc, j.Employer)
}

var (
	reHeavyVehicle     = regexp.MustCompile(`(?i)\b(truck|lorry|heavy|haulage|long[- ]haul|hgv|tipper|trailer|tanker|prime mover)\b`)
	rePassengerVehicle = regexp.MustCompile(`(?i)\b(school|bus|matatu|taxi|personal|chauffeur|car|psv|staff van|ambulance)\b`)
)

// sameDriving: a heavy-goods driver and a passenger (school, bus, personal)
// driver are different specialisations with different licences.
func sameDriving(seekerTitle, jobTitle string) bool {
	sh, sp := reHeavyVehicle.MatchString(seekerTitle), rePassengerVehicle.MatchString(seekerTitle)
	jh, jp := reHeavyVehicle.MatchString(jobTitle), rePassengerVehicle.MatchString(jobTitle)
	switch {
	case sh && !sp && jp && !jh:
		return false
	case sp && !sh && jh && !jp:
		return false
	}
	return true
}

// sameOccupationField reports false only when both titles name a field and
// share none.
func sameOccupationField(seekerTitle, jobTitle string) bool {
	a, b := domainsOf(seekerTitle), domainsOf(jobTitle)
	if a == 0 || b == 0 {
		return true
	}
	if shared := a & b; shared != 0 {
		if shared == domTransport {
			return sameDriving(seekerTitle, jobTitle)
		}
		return true
	}
	for d, adj := range adjacentDomains {
		if a&d != 0 && b&adj != 0 {
			return true
		}
	}
	return false
}
