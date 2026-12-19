package cv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// Weights sum to 100. Changing these is a user-visible score
// recalculation — bump the report's CVVersion scheme in lockstep so
// cached reports don't straddle different weight sets.
const (
	weightATS      = 20
	weightKeywords = 20
	weightImpact   = 25
	weightRoleFit  = 20
	weightClarity  = 15
)

// The components, by their wire names.
const (
	partATS      = "ats"
	partKeywords = "keywords"
	partImpact   = "impact"
	partRoleFit  = "role_fit"
	partClarity  = "clarity"
)

// Scorer computes a CVStrengthReport from the CV alone: the same CV and
// role always give the same report, with no AI call, so the emailed report
// and the advice on the site agree.
type Scorer struct{}

// NewScorer constructs a scorer.
func NewScorer() *Scorer { return &Scorer{} }

// subject is one CV being scored for one role.
type subject struct {
	text   string
	lower  string
	fields *extraction.CVFields
	role   string
	// occ is the occupation role names, nil when unknown.
	occ *occupation
	// english is false when the CV is clearly in another language.
	english bool
	// found and missing split occ's topics by whether the CV shows them.
	found, missing []string
}

func newSubject(cvText string, fields *extraction.CVFields, targetRole string) *subject {
	s := &subject{text: cvText, lower: strings.ToLower(cvText), fields: fields, role: strings.TrimSpace(targetRole)}
	if s.role == "" && fields != nil {
		s.role = strings.TrimSpace(fields.CurrentTitle)
	}
	s.occ = occupationOf(s.role)
	s.english = readsAsEnglish(cvText)
	if s.occ != nil {
		s.found, s.missing = s.occ.cover(cvEvidence(cvText, fields))
	}
	return s
}

// Score runs the full pipeline and returns an unfilled report:
// scores + priority fixes are set here, but the LLM-driven bullet
// rewrites are populated separately by fixes.go so callers can opt
// out of the extra LLM round-trip when they only need the score.
func (*Scorer) Score(_ context.Context, cvText string, fields *extraction.CVFields, targetRole string) *CVStrengthReport {
	s := newSubject(cvText, fields, targetRole)
	report := &CVStrengthReport{
		TargetRole:  s.role,
		GeneratedAt: time.Now().UTC(),
		CVVersion:   versionHash(cvText),
	}
	if s.occ != nil {
		report.RoleFamily = s.occ.name
	}

	// A part with a reason (why != "") is left out rather than guessed.
	part := func(name string, into *int, score int, why string) {
		if why != "" {
			report.NotScored = append(report.NotScored, NotScored{Component: name, Why: why})
			return
		}
		*into = score
	}
	c := &report.Components
	c.ATS = s.scoreATS()
	score, why := s.scoreKeywords()
	part(partKeywords, &c.Keywords, score, why)
	score, why = s.scoreImpact()
	part(partImpact, &c.Impact, score, why)
	score, why = s.scoreRoleFit()
	part(partRoleFit, &c.RoleFit, score, why)
	score, why = s.scoreClarity()
	part(partClarity, &c.Clarity, score, why)

	report.OverallScore = weightedOverall(report.Components, report.NotScored)
	report.PriorityFixes = detectPriorityFixes(s, report.Components, report.NotScored)
	return report
}

// weightedOverall combines the scored components with the documented
// weights, sharing out the weight of those left out. The output is integer
// 0-100 — half-points are rounded away so the UI never has to display
// fractions.
func weightedOverall(c ScoreComponents, left []NotScored) int {
	sum, weight := 0, 0
	for _, p := range []struct {
		name          string
		score, weight int
	}{
		{partATS, c.ATS, weightATS}, {partKeywords, c.Keywords, weightKeywords}, {partImpact, c.Impact, weightImpact},
		{partRoleFit, c.RoleFit, weightRoleFit}, {partClarity, c.Clarity, weightClarity},
	} {
		if !isLeftOut(left, p.name) {
			sum += p.score * p.weight
			weight += p.weight
		}
	}
	if weight == 0 {
		return 0
	}
	return int(math.Round(float64(sum) / float64(weight)))
}

func isLeftOut(left []NotScored, component string) bool {
	return slices.ContainsFunc(left, func(n NotScored) bool { return n.Component == component })
}

const (
	whyNoRole     = "Tell us the job you want, and we can check this part too."
	whyNotEnglish = "Your CV is not in English. For now we can only check the wording of CVs in English, so we left this part out."
)

func (s *subject) whyUnknownRole() string {
	if s.role == "" {
		return whyNoRole
	}
	return fmt.Sprintf("We do not yet know enough about %q jobs to judge this fairly, so we left it out of your score.", s.role)
}

// versionHash is a short content hash used to invalidate cached
// reports when the underlying CV text changes. First 16 hex chars are
// more than enough for uniqueness at our scale.
func versionHash(cvText string) string {
	sum := sha256.Sum256([]byte(cvText))
	return hex.EncodeToString(sum[:8])
}

// VersionHashText exposes the hash for staleness detection outside
// this package (e.g. the candidates HTTP handlers comparing a cached
// report version against the live CV text).
func VersionHashText(cvText string) string { return versionHash(cvText) }

// ── Structure (ats, 0-100) ───────────────────────────────────────────
// Penalises everything an applicant tracking system can't parse.
// Start at 100 and deduct for missing structural signals; floor at 0.
func (s *subject) scoreATS() int {
	score := 100

	// Length sanity. Very short = under-developed; very long = walls
	// of text. Both hurt ATS parsing.
	runeLen := len([]rune(s.text))
	switch {
	case runeLen < shortCV:
		score -= 30
	case runeLen > 15000:
		score -= 15
	}

	// Standard section headers. Each missing one costs 10 points so a
	// CV without Experience, Skills, and Education can still score in
	// the 60s if everything else is clean.
	for _, has := range []bool{s.hasExperience(), s.hasSkills(), s.hasEducation()} {
		if !has {
			score -= 10
		}
	}

	// Work history entries are the strongest structural signal.
	if s.fields != nil && len(s.fields.WorkHistory) == 0 {
		score -= 25
	}

	// A Summary/About section up top is how recruiters scan in 10s.
	if !s.hasSummary() {
		score -= 10
	}

	// Tables and column layouts are ATS poison; heuristic detection
	// flags "|" or "•" clustering, which is the most common form.
	if strings.Count(s.text, "|") > 20 {
		score -= 10
	}

	return clamp(score, 0, 100)
}

// shortCV is the length, in characters, under which a CV says too little.
const shortCV = 500

// The section checks look for the headings in an English CV. In another
// language they go by what was read out of it.
func (s *subject) hasExperience() bool {
	if !s.english {
		return s.fields == nil || len(s.fields.WorkHistory) > 0
	}
	return containsAny(s.lower, "experience", "employment", "work history", "career history")
}

func (s *subject) hasSkills() bool {
	if !s.english {
		return s.fields == nil || len(s.fields.StrongSkills)+len(s.fields.WorkingSkills) > 0
	}
	return containsAny(s.lower, "skills", "competenc")
}

func (s *subject) hasEducation() bool {
	if !s.english {
		return s.fields == nil || s.fields.Education != "" || len(s.fields.EducationHistory) > 0
	}
	return containsAny(s.lower, "education", "qualification", "training", "certificate")
}

func (s *subject) hasSummary() bool {
	return !s.english || containsAny(s.lower, "summary", "about", "profile", "objective")
}

func containsAny(s string, subs ...string) bool {
	return slices.ContainsFunc(subs, func(sub string) bool { return strings.Contains(s, sub) })
}

// ── Words for the job (keywords, 0-100) ──────────────────────────────
// How much of what employers ask for in the person's own occupation the CV
// shows. Left out when we do not know the occupation: no other job's words
// are a fair measure of it.
func (s *subject) scoreKeywords() (score int, leftOut string) {
	switch {
	case s.occ == nil:
		return 0, s.whyUnknownRole()
	case !s.english:
		return 0, whyNotEnglish
	}
	return topicScore(len(s.found), len(s.occ.topics)), ""
}

// ── Impact (0-100) ───────────────────────────────────────────────────
// Scans each bullet / summary sentence for signals of quantified
// outcome (numbers, units, strong verbs). Each bullet's score is
// averaged; the overall component is this average.
func (s *subject) scoreImpact() (score int, leftOut string) {
	if !s.english {
		return 0, whyNotEnglish
	}
	return scoreBullets(s.fields), ""
}

func scoreBullets(fields *extraction.CVFields) int {
	if fields == nil || len(fields.WorkHistory) == 0 {
		return 30 // no work history → inherent low cap
	}

	var bulletScores []int
	for _, job := range fields.WorkHistory {
		for _, bullet := range splitBullets(job.Summary) {
			bulletScores = append(bulletScores, scoreBullet(bullet))
		}
	}
	if len(bulletScores) == 0 {
		return 30
	}

	sum := 0
	for _, s := range bulletScores {
		sum += s
	}
	return clamp(sum/len(bulletScores), 0, 100)
}

// scoreBullet rates a single sentence / bullet point. Returns 0-100.
func scoreBullet(bullet string) int {
	lower := strings.ToLower(strings.TrimSpace(bullet))
	if lower == "" {
		return 0
	}

	score := 45 // a bullet that neither helps nor hurts

	// Quantified impact: numbers + a unit. "Cared for patients" is weak;
	// "Cared for 20 patients a shift" is strong.
	if numberPattern.MatchString(bullet) {
		score += 15
		if hasImpactUnit(lower) {
			score += 10
		}
	}

	// Strong action verb at the start. Recruiters expect the bullet
	// to start with a verb, not "Responsible for...".
	if startsWithStrongVerb(lower) {
		score += 15
	}
	if startsWithWeakVerb(lower) {
		score -= 25
	}

	// Outcome language — bullets mentioning the effect of the work
	// score higher than those that only describe the work.
	if containsAny(lower, "resulting in", "leading to", "which improved", "which reduced", "which increased", "achieving", "enabled", "unlocked") {
		score += 10
	}

	return clamp(score, 0, 100)
}

var numberPattern = regexp.MustCompile(`\b[0-9]+(?:\.[0-9]+)?[%kKmMbB]?\b`)

// goodBullet is the score of a line that needs no work: it says what was
// done and how much.
const goodBullet = 65

func hasImpactUnit(lower string) bool {
	return containsAny(lower,
		"%", " percent", " ms", "requests/", "req/s", "rps", "qps", "tb", "gb",
		"$", "usd", "eur", "gbp", "kes", "ugx", "tzs", "ngn", "zar", "ghs", "inr", "million", "thousand",
		"users", "customers", "clients", "people", "staff", "workers", "employees", "engineers", "members", "reports",
		"patients", "nurses", "beds", "homes", "households", "children", "families",
		"learners", "pupils", "students", "classes", "teachers",
		"meals", "guests", "covers", "tables", "rooms", "floors", "events",
		"trips", "deliveries", "parcels", "vehicles", "trucks", "cars", "km", "kilomet",
		"acre", "hectare", "litre", "liter", " kg", "tonne", "tons", "bags", "cows", "birds", "trees",
		"houses", "buildings", "units", "orders", "calls", "shops", "outlets", "branches", "projects", "villages",
		"a day", "per day", "a week", "per week", "a month", "per month", "a shift", "per shift", "daily",
	)
}

// strongVerbs are what people say they did at work, in every kind of job,
// in the base form; startsWithStrongVerb reads "cook", "cooked", "cooking"
// and "cooks" alike.
var strongVerbs = wordForms(
	"achieve administer advise analyse analyze answer arrange assemble assess attend audit automate bake balance braid "+
		"care carry chair check clean close coach collect compile complete conduct control cook coordinate counsel create cut "+
		"deliver design develop diagnose direct dispatch dispense draft enforce engage ensure establish evaluate examine execute facilitate file fit fix follow "+
		"generate grade guard guide handle harvest host identify implement improve increase inspect install interview introduce investigate "+
		"iron issue launch load maintain manage mark measure mediate mentor migrate milk mix monitor negotiate nurse operate optimise optimize "+
		"order organise organize oversee pack paint patrol perform plan plant plaster prepare present process procure produce promote protect prune "+
		"receive reconcile record recruit reduce refer register repair report research resolve restock reverse review run scale schedule screen "+
		"sew ship solve sort source spray start stock streamline supervise supply support teach test track train transport treat triage "+
		"update vaccinate visit wash water weed weld welcome wire wrote rewrite",
	// Irregular and doubled forms.
	"architected bought brought built building broke caught cutting did drew driven drove driving fed feeding found gave giving grew growing held holding "+
		"kept keeping laid laying led leading made making met meeting oversaw overseeing owned planned planning put ran running rewrote sewn sold selling "+
		"sent serve served serving set shipped spoke submitted swept taught teaching took taking trimmed trimming won winning writing written "+
		"build drive feed find give grow hold keep lay lead make meet own sell send speak sweep take trim win write hired hire fitted fitting",
)

// wordForms is each base verb with its regular endings, plus the irregular
// words as written.
func wordForms(bases, irregular string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(irregular) {
		out[w] = true
	}
	for _, w := range strings.Fields(bases) {
		stem := strings.TrimSuffix(w, "e")
		for _, f := range []string{w, w + "s", w + "es", stem + "ed", stem + "ing", strings.TrimSuffix(w, "y") + "ied", strings.TrimSuffix(w, "y") + "ies"} {
			out[f] = true
		}
	}
	return out
}

var weakVerbs = []string{
	"worked on", "worked with", "helped", "assisted", "responsible for",
	"participated in", "involved in", "contributed to", "tasked with",
}

func startsWithStrongVerb(lower string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(normaliseWords(lower)), " ")
	return strongVerbs[first]
}

func startsWithWeakVerb(lower string) bool {
	for _, v := range weakVerbs {
		if strings.HasPrefix(lower, v) {
			return true
		}
	}
	return false
}

// splitBullets breaks a work-history summary into individual bullets.
// Handles common formats: newline-separated, bullet-character prefixed,
// or period-terminated sentences.
func splitBullets(summary string) []string {
	if strings.TrimSpace(summary) == "" {
		return nil
	}
	// Prefer explicit newlines — LLM extraction usually preserves
	// them from the source CV.
	lines := strings.Split(summary, "\n")
	var out []string
	for _, line := range lines {
		// Strip common bullet prefixes.
		line = strings.TrimLeft(line, "-•*· ")
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	if len(out) > 1 {
		return out
	}
	// Fall back to sentence split on periods if the whole summary is
	// one line.
	for _, sent := range strings.Split(summary, ". ") {
		s := strings.TrimSpace(sent)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ── Clarity (0-100) ──────────────────────────────────────────────────
// Measures prose hygiene: sentence length, passive voice, buzzword
// density. Deductive: start at 100, subtract for each red flag.
func (s *subject) scoreClarity() (score int, leftOut string) {
	if !s.english {
		return 0, whyNotEnglish
	}
	return scoreProse(s.text), ""
}

func scoreProse(cvText string) int {
	score := 100
	lower := strings.ToLower(cvText)

	// Buzzword soup. Small list on purpose — over-counting penalises
	// CVs that legitimately mention strategy or synergy once.
	score -= 5 * len(buzzwordsIn(lower))

	// Passive-voice heuristic — "was/were + past participle". Not
	// perfect but good enough to nudge CVs towards active voice.
	passiveHits := passivePattern.FindAllString(lower, -1)
	if len(passiveHits) > 3 {
		score -= 10
	}
	if len(passiveHits) > 8 {
		score -= 10
	}

	// Average sentence length. Very long sentences (>30 words) are
	// harder to scan; very short (<5) look like fragments.
	avgLen := averageSentenceLength(cvText)
	if avgLen > 30 || (avgLen > 0 && avgLen < 5) {
		score -= 10
	}

	// "Responsible for" is the single most corrosive recruiter-cliche
	// phrase. Called out even though it's also caught in weakVerbs.
	if strings.Count(lower, "responsible for") >= 2 {
		score -= 10
	}

	return clamp(score, 0, 100)
}

func buzzwordsIn(lower string) []string {
	var out []string
	for _, bw := range []string{
		"synergy", "leverage", "paradigm", "value-add",
		"go-getter", "rockstar", "ninja", "guru",
		"dynamic team player", "results-oriented",
		"detail-oriented",
	} {
		if strings.Contains(lower, bw) {
			out = append(out, bw)
		}
	}
	return out
}

// Deliberately conservative — matches "was/were/been/being" + adjacent
// past participle ending in "ed/en". False positives on adjectives are
// rare and don't noticeably skew the score.
var passivePattern = regexp.MustCompile(`\b(was|were|been|being|is|are)\s+\w+(ed|en)\b`)

func averageSentenceLength(cvText string) float64 {
	sentences := regexp.MustCompile(`[.!?]+`).Split(cvText, -1)
	var words, nonEmpty int
	for _, s := range sentences {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		nonEmpty++
		words += len(strings.Fields(s))
	}
	if nonEmpty == 0 {
		return 0
	}
	return float64(words) / float64(nonEmpty)
}

// ── Fit for the job (role_fit, 0-100) ────────────────────────────────

// What the jobs on the CV can show, out of 60; the topics the CV covers
// give the other 40.
const (
	fitSameJobRecent = 60 // the same job, among the last two
	fitSameJobBefore = 45
	fitSameField     = 35 // another job in the same field
	fitStated        = 30 // only their own title, or what they studied
	fitTopics        = 40
	recentJobs       = 2
)

// scoreRoleFit measures how far the CV shows the person doing the job they
// want: whether their jobs are that job, and how much of it they describe.
// For an occupation we do not know, only a job with the same title says
// anything; without one the part is left out.
func (s *subject) scoreRoleFit() (score int, leftOut string) {
	titles := s.titleEvidence()
	if s.occ == nil {
		if titles < fitSameJobBefore {
			return 0, s.whyUnknownRole()
		}
		return titles * 4 / 3, "" // 80 recent, 60 before: what they did there is not checked
	}
	if !s.english {
		// The topics cannot be read, so the jobs alone decide, when they do.
		if titles == 0 {
			return 0, whyNotEnglish
		}
		return titles * 100 / fitSameJobRecent, ""
	}
	return titles + topicScore(len(s.found), len(s.occ.topics))*fitTopics/100, ""
}

// titleEvidence is what the job titles and studies on the CV show, 0-60.
func (s *subject) titleEvidence() int {
	if s.fields == nil || s.role == "" {
		return 0
	}
	same := func(title string) bool {
		if s.occ != nil {
			return s.occ.namedIn(title)
		}
		return sharesTitleWord(s.role, title)
	}
	best := 0
	for i, w := range s.fields.WorkHistory {
		switch {
		case same(w.Title) && i < recentJobs:
			return fitSameJobRecent
		case same(w.Title):
			best = max(best, fitSameJobBefore)
		case sameCategory(s.role, w.Title):
			best = max(best, fitSameField)
		}
	}
	if same(s.fields.CurrentTitle) {
		best = max(best, fitStated)
	}
	for _, e := range s.fields.EducationHistory {
		if same(e.Degree + " " + e.Field) {
			best = max(best, fitStated)
		}
	}
	return best
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
