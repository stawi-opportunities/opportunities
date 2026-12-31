package matching

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Fit explanation gap severities. A hard blocker is an explicit eligibility
// requirement the candidate does not appear to meet (for example a required
// licence or a blocked location); a soft gap is a requirement worth checking
// or addressing before applying, never a claim that the candidate lacks it.
const (
	FitGapHard = "hard"
	FitGapSoft = "soft"
)

// Fit why-now reasons: where a match or job-fit view came from.
const (
	WhyNowActiveRecommendation = "active_recommendation"
	WhyNowProfilePreferences   = "profile_preferences"
	WhyNowSimilarRole          = "similar_role"
	WhyNowBrowse               = "browse"
)

// FitExplanationVersion identifies the deterministic explanation builder.
const FitExplanationVersion = "deterministic-1"

// FitRequirement is one job requirement matched by real candidate evidence.
type FitRequirement struct {
	Requirement string `json:"requirement"`
	Evidence    string `json:"evidence"`
	Source      string `json:"source,omitempty"`
}

// FitGap is a requirement that was not found in the candidate's evidence.
// Kind is "hard" (an explicit eligibility blocker) or "soft" (a gap to check
// or address honestly). Action is guidance for the candidate; it never asks
// them to claim experience they do not have.
type FitGap struct {
	Requirement string `json:"requirement"`
	Kind        string `json:"kind"`
	Evidence    string `json:"evidence"`
	Action      string `json:"action,omitempty"`
}

// FitWhyNow answers "why am I seeing this?" for a candidate-job pair.
type FitWhyNow struct {
	Reason      string `json:"reason"`
	Explanation string `json:"explanation"`
}

// FitExplanation is the structured, grounded explanation for one
// candidate-opportunity pair. It is deterministic from the candidate's
// profile/CV evidence and the listing text/rules: no qualification is invented.
type FitExplanation struct {
	Summary         string           `json:"summary"`
	RequirementsMet []FitRequirement `json:"requirements_met,omitempty"`
	Gaps            []FitGap         `json:"gaps,omitempty"`
	WhyNow          FitWhyNow        `json:"why_now"`
	EvidenceSources []string         `json:"evidence_sources,omitempty"`
	ModelVersion    string           `json:"model_version,omitempty"`
}

// KeywordOverlap is the deterministic job-text vocabulary check shared by
// the free job-fit tool and the persisted match explanation.
type KeywordOverlap struct {
	Matched   []string
	Missing   []string
	Score     int
	TitleHits int
}

// KeywordEvidence compares significant job terms with the candidate's CV or
// profile text. Matched terms are those present in the candidate text;
// missing terms are gaps to check, never claims that the candidate lacks the
// skill. The order follows the listing so identical inputs give identical
// output.
func KeywordEvidence(profile, job, title string) KeywordOverlap {
	var out KeywordOverlap
	p := strings.ToLower(profile)
	if strings.TrimSpace(p) == "" {
		return out
	}
	j := strings.ToLower(job)
	pTokens := significantTokens(p)
	jobTokens := significantTokenList(j)
	if len(jobTokens) == 0 {
		return out
	}
	hits := 0
	out.Matched = make([]string, 0, 8)
	out.Missing = make([]string, 0, 8)
	for _, t := range jobTokens {
		if pTokens[t] {
			hits++
			if len(out.Matched) < 8 {
				out.Matched = append(out.Matched, t)
			}
			continue
		}
		if len(out.Missing) < 8 {
			out.Missing = append(out.Missing, t)
		}
	}
	score := int(float64(hits) / float64(len(jobTokens)) * 100)
	if score > 100 {
		score = 100
	}
	for _, w := range strings.Fields(strings.ToLower(title)) {
		if len(w) >= 4 && pTokens[w] {
			out.TitleHits++
		}
	}
	if out.TitleHits > 0 {
		score = min(100, score+10*out.TitleHits)
	}
	out.Score = score
	return out
}

// FitWhyNowFor resolves the reason for showing a listing from its feed
// context: an active recommendation wins; otherwise the matches feed is
// profile/preferences matching and other feeds are user-requested browse.
func FitWhyNowFor(filter FeedFilter, activeRecommendation bool) FitWhyNow {
	reason := WhyNowBrowse
	switch {
	case activeRecommendation:
		reason = WhyNowActiveRecommendation
	case filter == FilterMatches:
		reason = WhyNowProfilePreferences
	}
	return FitWhyNow{Reason: reason, Explanation: whyNowText(reason)}
}

// FitWhyNowForJobPage resolves why a job page fit check is shown. An active
// recommendation wins, then an existing match (profile/preferences), then a
// title that resembles the candidate's roles (similar-role suggestion), else
// explicit browse.
func FitWhyNowForJobPage(activeRecommendation, existingMatch bool, seeker *SeekerProfile, jobTitle string) FitWhyNow {
	reason := WhyNowBrowse
	switch {
	case activeRecommendation:
		reason = WhyNowActiveRecommendation
	case existingMatch:
		reason = WhyNowProfilePreferences
	case similarRole(seeker, jobTitle):
		reason = WhyNowSimilarRole
	}
	return FitWhyNow{Reason: reason, Explanation: whyNowText(reason)}
}

func whyNowText(reason string) string {
	switch reason {
	case WhyNowActiveRecommendation:
		return "This is your current job recommendation, chosen from your CV and job preferences."
	case WhyNowProfilePreferences:
		return "Shown because this role matches your CV and job preferences."
	case WhyNowSimilarRole:
		return "Suggested because this role is similar to work listed on your profile."
	default:
		return "You are browsing jobs; this role is not your current active recommendation."
	}
}

func similarRole(p *SeekerProfile, jobTitle string) bool {
	if p == nil || strings.TrimSpace(jobTitle) == "" || len(p.Titles) == 0 {
		return false
	}
	jobTokens := significantTokens(jobTitle)
	if len(jobTokens) == 0 {
		return false
	}
	for _, title := range p.Titles {
		for tok := range significantTokens(title) {
			if jobTokens[tok] {
				return true
			}
		}
	}
	return false
}

// BuildFitExplanation builds a structured explanation from real candidate
// profile/CV evidence and the job listing. It never invents a qualification:
// matched requirements cite where the evidence was found, and missing
// evidence is stated plainly. fit may be nil (for a text-only job-fit check)
// and seeker may be nil/empty (missing evidence).
func BuildFitExplanation(seeker *SeekerProfile, job JobFacts, fit *FitResult, why FitWhyNow) FitExplanation {
	if why.Reason == "" {
		why = FitWhyNow{Reason: WhyNowBrowse, Explanation: whyNowText(WhyNowBrowse)}
	}
	out := FitExplanation{WhyNow: why, ModelVersion: FitExplanationVersion}

	candidateText := strings.TrimSpace(candidateEvidenceText(seeker))
	jobText := strings.TrimSpace(jobEvidenceText(job))
	out.EvidenceSources = evidenceSources(seeker, candidateText, fit)

	if jobText == "" {
		out.Summary = "This listing does not include enough detail to check requirements yet."
		return out
	}
	if candidateText == "" {
		out.Summary = "No CV or profile evidence was found yet, so we cannot check this role's requirements. Add your work history or upload a CV to see matched requirements and gaps."
		return out
	}

	met, gaps := buildRequirements(seeker, candidateText, job, jobText, fit)
	out.RequirementsMet = met
	out.Gaps = gaps
	out.Summary = explanationSummary(met, gaps)
	return out
}

func candidateEvidenceText(p *SeekerProfile) string {
	if p == nil {
		return ""
	}
	if text := strings.TrimSpace(p.EvidenceText); text != "" {
		return text
	}
	// Profiles built without EvidenceText (older callers/tests): use the
	// structured fields actually present rather than inventing anything.
	var parts []string
	parts = append(parts, p.Titles...)
	parts = append(parts, p.Skills...)
	if p.Industry != "" {
		parts = append(parts, p.Industry)
	}
	if p.Years > 0 {
		parts = append(parts, fmt.Sprintf("%d years", p.Years))
	}
	parts = append(parts, p.Languages...)
	return strings.Join(parts, "\n")
}

func jobEvidenceText(j JobFacts) string {
	desc := reTagStrip.ReplaceAllString(j.Description, " ")
	parts := make([]string, 0, 3)
	if t := strings.TrimSpace(j.Title); t != "" {
		parts = append(parts, t)
	}
	if d := strings.TrimSpace(desc); d != "" {
		parts = append(parts, d)
	}
	if len(j.SkillsRequired) > 0 {
		parts = append(parts, strings.Join(j.SkillsRequired, " "))
	}
	if len(j.SkillsNiceToHave) > 0 {
		parts = append(parts, strings.Join(j.SkillsNiceToHave, " "))
	}
	return strings.Join(parts, "\n")
}

func evidenceSources(seeker *SeekerProfile, candidateText string, fit *FitResult) []string {
	var sources []string
	if candidateText != "" {
		sources = append(sources, "candidate_profile_or_cv")
	}
	if seeker != nil && len(seeker.Skills) > 0 {
		sources = append(sources, "candidate_skills")
	}
	sources = append(sources, "job_listing")
	if fit != nil {
		sources = append(sources, "fit_rules")
	}
	return sources
}

func buildRequirements(seeker *SeekerProfile, candidateText string, job JobFacts, jobText string, fit *FitResult) ([]FitRequirement, []FitGap) {
	overlap := KeywordEvidence(candidateText, jobText, job.Title)
	seenMet := map[string]bool{}
	seenGap := map[string]bool{}
	var met []FitRequirement
	var gaps []FitGap

	addMet := func(requirement, evidence, source string) {
		key := strings.ToLower(strings.TrimSpace(requirement))
		if key == "" || seenMet[key] || seenGap[key] {
			return
		}
		seenMet[key] = true
		met = append(met, FitRequirement{Requirement: requirement, Evidence: evidence, Source: source})
	}
	addGap := func(requirement, kind, evidence, action string) {
		key := strings.ToLower(strings.TrimSpace(requirement))
		if key == "" || seenGap[key] || seenMet[key] {
			return
		}
		if kind == "" {
			kind = FitGapSoft
		}
		seenGap[key] = true
		gaps = append(gaps, FitGap{Requirement: requirement, Kind: kind, Evidence: evidence, Action: action})
	}

	checkSkill := func(skill string, required bool) {
		skill = strings.TrimSpace(skill)
		if skill == "" || len([]rune(skill)) < 2 {
			return
		}
		if termInSkills(seeker, skill) {
			addMet(skill, fmt.Sprintf("Your skills list includes %q", skill), "skills")
			return
		}
		if containsFold(candidateText, skill) {
			addMet(skill, fmt.Sprintf("Your CV/profile mentions %q", skill), "candidate_profile_or_cv")
			return
		}
		kind := FitGapSoft
		if required && isHardRequirement(skill, jobText) {
			kind = FitGapHard
		}
		addGap(skill, kind, fmt.Sprintf("%q was not found in your CV, profile or skills.", skill), gapAction(skill, kind))
	}

	for _, skill := range job.SkillsRequired {
		checkSkill(skill, true)
	}
	for _, skill := range job.SkillsNiceToHave {
		checkSkill(skill, false)
	}

	for _, term := range overlap.Matched {
		evidence, source := evidenceForKeyword(seeker, term)
		addMet(term, evidence, source)
	}
	for _, term := range overlap.Missing {
		kind := FitGapSoft
		if isHardRequirement(term, jobText) {
			kind = FitGapHard
		}
		addGap(term, kind, fmt.Sprintf("%q was not found in your CV or profile text.", term), gapAction(term, kind))
	}

	// Fit rule outcomes add requirement/risk information the keyword check
	// cannot see: blocked eligibility and known near-miss soft gaps.
	if fit != nil {
		if fit.Blocked {
			req, evidence, action := blockedGap(*fit, job)
			addGap(req, FitGapHard, evidence, action)
		} else {
			if fit.Location == LocationUnknown {
				addGap("Work location",
					FitGapSoft,
					"The listing does not clearly state where the role is based or its remote policy.",
					"Confirm the location or remote policy with the employer before applying.")
			}
			switch {
			case fit.Gap > 0:
				addGap("Seniority or experience level",
					FitGapSoft,
					"The listing appears to ask for more experience or a higher level than your profile shows.",
					"Check the stated years and level, highlight the most relevant experience you genuinely have, and consider roles that match your current level if this is a stretch.")
			case fit.Gap < 0:
				addGap("Seniority or experience level",
					FitGapSoft,
					"The role may be a step below your current level.",
					"Apply if the scope and pay fit what you want, and make clear the level and scope you are targeting.")
			}
		}
	}

	met = limitRequirements(met, 6)
	// Keep hard blockers first so a capped list never hides an eligibility risk.
	sortGapsHardFirst(gaps)
	if len(gaps) > 8 {
		gaps = gaps[:8]
	}
	return met, gaps
}

func limitRequirements(in []FitRequirement, max int) []FitRequirement {
	if len(in) <= max {
		return in
	}
	return in[:max]
}

func sortGapsHardFirst(gaps []FitGap) {
	// Stable insertion keeps listing order within each severity.
	for i := 1; i < len(gaps); i++ {
		for j := i; j > 0 && gaps[j].Kind == FitGapHard && gaps[j-1].Kind != FitGapHard; j-- {
			gaps[j], gaps[j-1] = gaps[j-1], gaps[j]
		}
	}
}

func termInSkills(seeker *SeekerProfile, term string) bool {
	if seeker == nil {
		return false
	}
	for _, s := range seeker.Skills {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if strings.EqualFold(s, term) || containsFold(s, term) || containsFold(term, s) {
			return true
		}
	}
	return false
}

func evidenceForKeyword(seeker *SeekerProfile, term string) (string, string) {
	if termInSkills(seeker, term) {
		return fmt.Sprintf("Your skills list includes %q", term), "skills"
	}
	if seeker != nil {
		for _, title := range seeker.Titles {
			if containsFold(title, term) {
				return fmt.Sprintf("Your role title %q matches this term", title), "candidate_profile_or_cv"
			}
		}
	}
	return fmt.Sprintf("Your CV/profile mentions %q", term), "candidate_profile_or_cv"
}

func containsFold(haystack, needle string) bool {
	needle = strings.TrimSpace(strings.ToLower(needle))
	if needle == "" {
		return false
	}
	return strings.Contains(strings.ToLower(haystack), needle)
}

var reHardCue = regexp.MustCompile(`(?i)\b(must[\s-]+have|mandatory|essential|licen[cs]e|certification|certified|accredited|authori[sz]ed to work|eligible to work|work permit|visa|fluent|native speaker|degree|bachelor|master|phd|doctorate)\b`)
var reSoftCue = regexp.MustCompile(`(?i)\b(preferred|nice[\s-]+to[\s-]+have|a plus|bonus|desirable|good to have)\b`)
var hardTermPatterns = []string{
	"licence", "license", "certification", "certified", "accredited", "authorization", "authorisation",
	"work permit", "visa", "fluent", "native speaker", "bachelor", "master", "doctorate", "phd", "mba",
	"cpa", "acca", "cfa", "pmp", "cdl", "rn", "registration", "registered",
}

func isHardRequirement(term, jobText string) bool {
	termLower := strings.ToLower(strings.TrimSpace(term))
	if termLower == "" {
		return false
	}
	for _, p := range hardTermPatterns {
		if termLower == p || strings.Contains(termLower, p) {
			return true
		}
	}
	// Look at the sentence or bullet line that mentions the term. A
	// preferred/nice-to-have context overrides a mandatory word in the same
	// sentence; bullets without punctuation are evaluated line by line.
	for _, line := range strings.FieldsFunc(jobText, func(r rune) bool { return r == '\n' || r == '\r' }) {
		segments := splitSentences(line)
		if len(segments) == 0 {
			segments = []string{line}
		}
		for _, sentence := range segments {
			if !containsFold(sentence, term) {
				continue
			}
			if reSoftCue.MatchString(sentence) {
				continue
			}
			if reHardCue.MatchString(sentence) {
				return true
			}
		}
	}
	return false
}

func splitSentences(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '.', '!', '?':
			if i+1 == len(text) || text[i+1] == ' ' || text[i+1] == '\n' || text[i+1] == '\r' {
				if s := strings.TrimSpace(text[start : i+1]); s != "" {
					out = append(out, s)
				}
				start = i + 1
			}
		}
	}
	if s := strings.TrimSpace(text[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

func gapAction(requirement, kind string) string {
	if kind == FitGapHard {
		return fmt.Sprintf("This looks like a must-have requirement for %q. Check whether you can show it in your CV before applying, and do not claim it if you do not have it.", requirement)
	}
	return fmt.Sprintf("If you have real experience with %q, add it to your CV and skills. Otherwise, highlight closely related work you have done and target roles that do not require it.", requirement)
}

func blockedGap(fit FitResult, job JobFacts) (requirement, evidence, action string) {
	switch fit.Reason {
	case "location":
		loc := strings.TrimSpace(job.LocationText)
		if loc == "" {
			loc = CountryName(job.Country)
		}
		req := "Work location"
		ev := "The role's location does not match the locations on your profile and preferences."
		if loc != "" {
			req = "Work location: " + loc
			ev = fmt.Sprintf("The role is based in %s, which does not match your stated locations or remote preference.", loc)
		}
		return req, ev, "Only apply if you are eligible and willing to work in this location or under this work arrangement."
	case "language":
		return "Language requirement",
			"The posting's language does not match the languages listed on your profile.",
			"Check the language requirement in the posting before applying."
	case "seniority":
		return "Seniority or experience level",
			"The role's level or stated experience appears outside the range you are targeting.",
			"Check the level and experience requirement; target roles closer to your level if this one is out of range."
	case "occupation":
		return "Role occupation fit",
			"Your profile's roles do not clearly match this occupation.",
			"Check that the role is in the field you want before applying, or widen your target roles in preferences."
	default:
		if fit.Reason != "" {
			return "Eligibility requirement",
				fmt.Sprintf("The listing failed a fit check (%s).", fit.Reason),
				"Review the requirement before applying."
		}
	}
	return "Eligibility requirement", "This role does not appear to meet your profile's requirements.", "Review the role details before applying."
}

func explanationSummary(met []FitRequirement, gaps []FitGap) string {
	if len(met) == 0 && len(gaps) == 0 {
		return "No clear requirement overlap or gaps were found in the listing text checked."
	}
	hard, soft := 0, 0
	for _, g := range gaps {
		if g.Kind == FitGapHard {
			hard++
		} else {
			soft++
		}
	}
	var parts []string
	if len(met) > 0 {
		parts = append(parts, fmt.Sprintf("%d requirement%s matched from your CV/profile", len(met), plural(len(met), "", "s")))
	} else {
		parts = append(parts, "No requirements were matched from your CV/profile")
	}
	switch {
	case hard > 0 && soft > 0:
		parts = append(parts, fmt.Sprintf("%d must-have gap%s and %d soft gap%s to check", hard, plural(hard, "", "s"), soft, plural(soft, "", "s")))
	case hard > 0:
		parts = append(parts, fmt.Sprintf("%d must-have gap%s to check", hard, plural(hard, "", "s")))
	case soft > 0:
		parts = append(parts, fmt.Sprintf("%d soft gap%s to check", soft, plural(soft, "", "s")))
	default:
		parts = append(parts, "no gaps found in the text checked")
	}
	return strings.Join(parts, "; ") + "."
}

// significantTokens returns the unique significant terms in s.
func significantTokens(s string) map[string]bool {
	list := significantTokenList(s)
	out := make(map[string]bool, len(list))
	for _, t := range list {
		out[t] = true
	}
	return out
}

// significantTokenList returns the unique significant terms in s in first
// appearance order. It is deterministic so match/gap keyword lists do not
// change between identical requests.
func significantTokenList(s string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 12)
	for _, w := range strings.Fields(strings.ToLower(s)) {
		w = strings.Trim(w, ".,;:()[]{}\"'`“”‘’")
		if (len([]rune(w)) < 4 && !shortKeywordTokens[w]) || jobFitFiller[w] || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// shortKeywordTokens are meaningful short job terms (technology and
// credential abbreviations) kept despite the 4-rune floor.
var shortKeywordTokens = map[string]bool{
	"sql": true, "aws": true, "gcp": true, "api": true, "php": true, "css": true,
	"cpa": true, "cfa": true, "pmp": true, "cdl": true, "rn": true, "hr": true,
	"ui": true, "ux": true, "qa": true, "bi": true, "ml": true, "ai": true,
	"js": true, "ts": true, "c++": true, "c#": true, ".net": true, "sap": true,
	"erp": true, "crm": true, "seo": true,
}

// jobFitFiller are words that carry no qualification signal in a job advert
// or a CV summary. Kept as a map so token order stays deterministic.
var jobFitFiller = map[string]bool{
	"with": true, "from": true, "that": true, "this": true, "have": true, "will": true,
	"your": true, "their": true, "about": true, "into": true, "over": true, "under": true,
	"than": true, "then": true, "them": true, "were": true, "been": true, "being": true,
	"also": true, "such": true, "more": true, "most": true, "other": true, "some": true,
	"role": true, "team": true, "work": true, "working": true, "experience": true,
	"years": true, "using": true,
	// Common advert boilerplate; not evidence of a qualification.
	"looking": true, "hiring": true, "need": true, "needs": true, "needed": true,
	"skilled": true, "skills": true, "requirements": true, "responsibilities": true,
	"benefits": true, "apply": true, "applicants": true, "candidate": true,
	"candidates": true, "company": true, "position": true, "opportunity": true,
	"required": true, "preferred": true, "join": true, "must": true, "ability": true,
	"knows": true, "knowledge": true, "strong": true, "excellent": true, "good": true,
	"great": true, "least": true, "plus": true, "bonus": true, "nice": true, "qualification": true,
	"qualifications": true, "duties": true, "responsible": true, "including": true,
	"across": true, "within": true, "where": true, "while": true, "which": true,
	"what": true, "when": true, "would": true, "should": true, "could": true,
	"able": true, "include": true, "includes": true, "included": true,
}

// parseStringListJSON decodes a JSON array attribute into trimmed strings,
// ignoring non-string entries (source attributes are untrusted).
func parseStringListJSON(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var vals []any
	if err := json.Unmarshal([]byte(raw), &vals); err != nil {
		return nil
	}
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if s, ok := v.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}
