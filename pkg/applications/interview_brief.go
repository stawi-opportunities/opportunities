package applications

import (
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// JobContext is the public/application job snapshot used to ground a brief.
// It only holds fields from the job posting and the application record.
type JobContext struct {
	OpportunityID  string
	Title          string
	Employer       string
	URL            string
	Source         string
	Description    string
	City           string
	Region         string
	Country        string
	Remote         bool
	EmploymentType string
	Seniority      string
	Currency       string
	AmountMin      *float64
	AmountMax      *float64
	PostedAt       *time.Time
	Deadline       *time.Time
}

// CandidateWorkEntry is one real work-history row from the candidate's CV/profile.
type CandidateWorkEntry struct {
	Title   string
	Company string
	Summary string
	Dates   string
}

// CandidateContext is the candidate's own profile/CV evidence. Missing fields
// stay empty; the brief generator marks them rather than filling them in.
type CandidateContext struct {
	Name            string
	CurrentTitle    string
	TargetJobTitle  string
	Seniority       string
	YearsExperience int
	Education       string
	Certifications  string
	Bio             string
	SummaryText     string
	Qualifications  string
	Skills          []string
	StrongSkills    []string
	WorkingSkills   []string
	Languages       []string
	WorkHistory     []CandidateWorkEntry
}

// InterviewContext is an optional candidate-recorded interview for logistics
// and timezone-aware reminders.
type InterviewContext struct {
	InterviewID string
	StageType   string
	Timezone    string
	Location    string
	MeetingLink string
	Notes       string
	ScheduledAt *time.Time
}

// BriefFact is a sourced fact (never an inference).
type BriefFact struct {
	Label  string `json:"label"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// STAROutline is a suggested answer structure. Bracketed prompts and
// placeholders are not facts; Evidence lists only real profile fields used.
type STAROutline struct {
	Situation string   `json:"situation"`
	Task      string   `json:"task"`
	Action    string   `json:"action"`
	Result    string   `json:"result"`
	Evidence  []string `json:"evidence,omitempty"`
	Missing   bool     `json:"missing"`
}

// BriefQuestion is one likely interview question with its basis and a
// grounded outline.
type BriefQuestion struct {
	Question      string      `json:"question"`
	Basis         string      `json:"basis"`
	Evidence      string      `json:"evidence,omitempty"`
	Likelihood    string      `json:"likelihood"`
	GapNote       string      `json:"gap_note,omitempty"`
	AnswerOutline STAROutline `json:"answer_outline"`
}

// QuestionToAsk is a suggested question for the candidate to ask.
type QuestionToAsk struct {
	Question string `json:"question"`
	Why      string `json:"why"`
	Basis    string `json:"basis"`
}

// InterviewLogistics captures the recorded interview details and what is missing.
type InterviewLogistics struct {
	ScheduledAt *time.Time `json:"scheduled_at,omitempty"`
	LocalTime   string     `json:"local_time,omitempty"`
	Timezone    string     `json:"timezone,omitempty"`
	Location    string     `json:"location,omitempty"`
	MeetingLink string     `json:"meeting_link,omitempty"`
	StageType   string     `json:"stage_type,omitempty"`
	Missing     []string   `json:"missing,omitempty"`
}

// InterviewBrief is the persisted, structured prep pack.
type InterviewBrief struct {
	GeneratedAt        time.Time          `json:"generated_at"`
	RoleSummary        string             `json:"role_summary"`
	JobSnapshot        BriefJobSnapshot   `json:"job_snapshot"`
	Facts              []BriefFact        `json:"facts"`
	Inferences         []BriefFact        `json:"inferences"`
	CompanyContext     []BriefFact        `json:"company_context"`
	CompanyContextNote string             `json:"company_context_note"`
	LikelyQuestions    []BriefQuestion    `json:"likely_questions"`
	QuestionsToAsk     []QuestionToAsk    `json:"questions_to_ask"`
	Logistics          InterviewLogistics `json:"logistics"`
	Checklist          []string           `json:"checklist"`
	MissingEvidence    []string           `json:"missing_evidence"`
	Disclaimers        []string           `json:"disclaimers"`
}

// BriefJobSnapshot is the application's own job snapshot.
type BriefJobSnapshot struct {
	Title    string `json:"title"`
	Employer string `json:"employer,omitempty"`
	URL      string `json:"url,omitempty"`
	Source   string `json:"source,omitempty"`
}

// InterviewBriefInput is everything the deterministic brief generator may use.
type InterviewBriefInput struct {
	Application Application
	Job         *JobContext
	Candidate   *CandidateContext
	Interview   *InterviewContext
	Now         time.Time
}

var (
	reHTMLTag = regexp.MustCompile(`<[^>]+>`)
	reSpaces  = regexp.MustCompile(`\s+`)
)

var briefStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "your": true, "you": true, "are": true, "our": true, "will": true,
	"have": true, "has": true, "had": true, "was": true, "were": true, "not": true,
	"but": true, "all": true, "can": true, "may": true, "more": true, "most": true,
	"their": true, "they": true, "them": true, "who": true, "what": true, "when": true,
	"where": true, "which": true, "while": true, "into": true, "over": true, "under": true,
	"about": true, "also": true, "such": true, "than": true, "then": true, "there": true,
	"these": true, "those": true, "been": true, "being": true, "each": true, "other": true,
	"some": true, "any": true, "how": true, "why": true, "job": true, "role": true,
	"work": true, "working": true, "experience": true, "experienced": true, "team": true,
	"teams": true, "skills": true, "skill": true, "ability": true, "able": true,
	"strong": true, "good": true, "excellent": true, "including": true, "include": true,
	"includes": true, "across": true, "within": true, "using": true, "use": true, "used": true,
	"must": true, "should": true, "would": true, "could": true, "well": true, "years": true,
	"year": true, "plus": true, "etc": true, "new": true, "one": true, "two": true,
	"three": true, "per": true, "via": true, "you'll": true, "we're": true, "we": true,
	"look": true, "looking": true, "join": true, "joining": true, "help": true, "make": true,
	"need": true, "needs": true, "needed": true, "require": true, "required": true, "requires": true,
	"requirement": true, "requirements": true, "responsibility": true, "responsibilities": true,
	"build": true, "building": true, "report": true, "reports": true, "reporting": true,
	"daily": true, "weekly": true, "monthly": true, "candidate": true, "candidates": true,
	"apply": true, "application": true, "applications": true, "company": true, "position": true,
	"opportunity": true, "benefits": true, "salary": true, "ideal": true, "preferred": true,
	"knowledge": true, "understanding": true, "familiarity": true, "proficiency": true,
}

func plainText(s string) string {
	s = reHTMLTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	return out
}

func allCandidateSkills(c *CandidateContext) []string {
	if c == nil {
		return nil
	}
	out := make([]string, 0, len(c.StrongSkills)+len(c.Skills)+len(c.WorkingSkills))
	out = append(out, c.StrongSkills...)
	out = append(out, c.Skills...)
	out = append(out, c.WorkingSkills...)
	return dedupeStrings(out)
}

func candidateEvidenceText(c *CandidateContext) string {
	if c == nil {
		return ""
	}
	parts := []string{c.CurrentTitle, c.TargetJobTitle, c.Bio, c.SummaryText, c.Qualifications,
		c.Education, c.Certifications, strings.Join(allCandidateSkills(c), " ")}
	for _, w := range c.WorkHistory {
		parts = append(parts, w.Title, w.Company, w.Summary, w.Dates)
	}
	return strings.ToLower(strings.Join(parts, "\n"))
}

func candidateHasEvidence(c *CandidateContext) bool {
	if c == nil {
		return false
	}
	if strings.TrimSpace(candidateEvidenceText(c)) != "" {
		return true
	}
	return c.YearsExperience > 0 || len(c.Languages) > 0
}

func containsWord(haystack, needle string) bool {
	needle = strings.ToLower(strings.TrimSpace(needle))
	if needle == "" || haystack == "" {
		return false
	}
	idx := strings.Index(strings.ToLower(haystack), needle)
	return idx >= 0
}

// salientTerms returns job-description terms grounded in the posting, ranked
// by real candidate-skill matches, then description frequency. It never
// invents terms not present in the description or candidate skills.
func salientTerms(job *JobContext, cand *CandidateContext) []string {
	var out []string
	used := map[string]bool{}
	add := func(term string) {
		term = strings.TrimSpace(term)
		if term == "" || len([]rune(term)) < 2 {
			return
		}
		key := strings.ToLower(term)
		if used[key] || briefStopwords[key] {
			return
		}
		used[key] = true
		out = append(out, term)
	}
	desc := ""
	if job != nil {
		desc = plainText(job.Description)
	}
	// Candidate skills present in the job posting are the strongest, real link.
	for _, s := range allCandidateSkills(cand) {
		if job != nil && (containsWord(desc, s) || containsWord(job.Title, s)) {
			add(s)
		}
		if len(out) >= 4 {
			break
		}
	}
	if desc == "" {
		return out
	}
	// Rank remaining description tokens by frequency, then first appearance.
	freq := map[string]int{}
	first := map[string]int{}
	skip := map[string]bool{}
	for _, src := range []string{job.Title, job.Employer} {
		for _, w := range strings.FieldsFunc(strings.ToLower(src), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}) {
			if len(w) >= 2 {
				skip[w] = true
			}
		}
	}
	lower := strings.ToLower(desc)
	fields := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '+' && r != '#'
	})
	for i, w := range fields {
		w = strings.TrimSpace(w)
		if len(w) < 3 || briefStopwords[w] || used[w] || skip[w] {
			continue
		}
		if _, err := time.Parse("2006", w); err == nil {
			continue
		}
		if freq[w] == 0 {
			first[w] = i
		}
		freq[w]++
	}
	type termScore struct {
		term  string
		count int
		first int
	}
	scores := make([]termScore, 0, len(freq))
	for t, n := range freq {
		scores = append(scores, termScore{term: t, count: n, first: first[t]})
	}
	sort.Slice(scores, func(i, j int) bool {
		if scores[i].count != scores[j].count {
			return scores[i].count > scores[j].count
		}
		return scores[i].first < scores[j].first
	})
	for _, s := range scores {
		add(s.term)
		if len(out) >= 5 {
			break
		}
	}
	_ = lower
	return out
}

func sentenceWithTerm(desc, term string) string {
	text := plainText(desc)
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	t := strings.ToLower(term)
	idx := strings.Index(lower, t)
	if idx < 0 {
		return ""
	}
	start := idx
	for start > 0 && !strings.ContainsRune(".!?\n", rune(text[start-1])) {
		start--
	}
	end := idx + len(t)
	for end < len(text) && !strings.ContainsRune(".!?\n", rune(text[end])) {
		end++
	}
	snippet := strings.TrimSpace(text[start:end])
	if len([]rune(snippet)) > 200 {
		snippet = string([]rune(snippet)[:200]) + "…"
	}
	return snippet
}

func matchingSkills(cand *CandidateContext, term string) []string {
	var out []string
	for _, s := range allCandidateSkills(cand) {
		if containsWord(s, term) || containsWord(term, s) {
			out = append(out, s)
		}
	}
	return dedupeStrings(out)
}

func matchingWorkEntry(cand *CandidateContext, term string) *CandidateWorkEntry {
	if cand == nil {
		return nil
	}
	for i := range cand.WorkHistory {
		w := cand.WorkHistory[i]
		text := strings.Join([]string{w.Title, w.Company, w.Summary}, " ")
		if term == "" || containsWord(text, term) {
			return &w
		}
	}
	return nil
}

func buildOutline(cand *CandidateContext, term string) STAROutline {
	outline := STAROutline{}
	if cand == nil || !candidateHasEvidence(cand) {
		outline.Situation = "[Choose a real example from your own experience — no CV/profile evidence is stored in Stawi CV yet.]"
		outline.Task = "[Describe the goal or problem you were responsible for.]"
		outline.Action = "[Describe what you personally did, step by step.]"
		outline.Result = "[State the real outcome; add a number only if it is true.]"
		outline.Missing = true
		return outline
	}
	skills := matchingSkills(cand, term)
	entry := matchingWorkEntry(cand, term)
	var evidence []string
	if entry != nil {
		bits := []string{}
		if entry.Title != "" {
			bits = append(bits, entry.Title)
		}
		if entry.Company != "" {
			bits = append(bits, "at "+entry.Company)
		}
		if entry.Dates != "" {
			bits = append(bits, "("+entry.Dates+")")
		}
		if len(bits) > 0 {
			outline.Situation = "Use your role as " + strings.Join(bits, " ") + "."
		} else {
			outline.Situation = "[Choose a real example from your work history.]"
		}
		if entry.Summary != "" {
			summary := entry.Summary
			if len([]rune(summary)) > 220 {
				summary = string([]rune(summary)[:220]) + "…"
			}
			outline.Task = "Your CV records: " + summary
			evidence = append(evidence, "CV work history summary: "+summary)
		} else {
			outline.Task = "[Describe the goal you were responsible for in this role.]"
		}
		if entry.Title != "" && entry.Company != "" {
			evidence = append(evidence, "CV work history: "+entry.Title+" at "+entry.Company)
		} else if entry.Title != "" {
			evidence = append(evidence, "CV work history: "+entry.Title)
		}
	} else {
		outline.Situation = "[Choose a real example from your experience that fits this question.]"
		outline.Task = "[Describe the goal or challenge you faced.]"
	}
	if len(skills) > 0 {
		outline.Action = "Show how you actually used " + strings.Join(skills, ", ") + " in that example."
		evidence = append(evidence, "Profile skills: "+strings.Join(skills, ", "))
	} else if term != "" {
		outline.Action = "[Describe the concrete actions you personally took. No matching skill is listed in your profile for \"" + term + "\".]"
	} else {
		outline.Action = "[Describe the concrete actions you personally took.]"
	}
	outline.Result = "[State the real outcome; add a number only if it is true.]"
	outline.Evidence = dedupeStrings(evidence)
	outline.Missing = len(outline.Evidence) == 0 || (term != "" && len(skills) == 0 && entry == nil)
	return outline
}

// GenerateInterviewBrief deterministically builds a grounded prep pack. It
// separates sourced facts from inferences and marks missing evidence instead
// of inventing company details, experience or achievements.
func GenerateInterviewBrief(in InterviewBriefInput) InterviewBrief {
	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	app := in.Application
	job := in.Job
	cand := in.Candidate
	if job == nil {
		job = &JobContext{}
	}
	title := firstNonEmpty(job.Title, app.JobTitle)
	employer := firstNonEmpty(job.Employer, app.EmployerName)
	jobURL := firstNonEmpty(job.URL, app.JobURL)
	jobSource := firstNonEmpty(job.Source, app.JobSource)

	brief := InterviewBrief{
		GeneratedAt:     now,
		JobSnapshot:     BriefJobSnapshot{Title: title, Employer: employer, URL: jobURL, Source: jobSource},
		Facts:           []BriefFact{},
		Inferences:      []BriefFact{},
		CompanyContext:  []BriefFact{},
		LikelyQuestions: []BriefQuestion{},
		QuestionsToAsk:  []QuestionToAsk{},
		Checklist:       []string{},
		MissingEvidence: []string{},
		Disclaimers: []string{
			"Generated from your application record, the job posting stored in Stawi CV and your own CV/profile only.",
			"Facts are labelled with their source; likely questions and evaluation areas are inferences, not employer statements.",
			"No application email, message or stage is sent or changed automatically.",
		},
	}
	brief.Logistics.Missing = []string{}

	// --- Role facts ---
	if title != "" {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Role", Value: title, Source: "job_posting"})
	} else {
		brief.MissingEvidence = append(brief.MissingEvidence, "Job title is not recorded in the application or job posting.")
	}
	if employer != "" {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Employer", Value: employer, Source: "job_posting"})
	} else {
		brief.MissingEvidence = append(brief.MissingEvidence, "Employer name is not recorded.")
	}
	if jobURL != "" {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Job link", Value: jobURL, Source: "job_posting"})
	}
	if loc := joinNonEmpty(", ", firstNonEmpty(job.City, job.Region), job.Country); loc != "" {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Location", Value: loc, Source: "job_posting"})
	}
	if job.Remote {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Remote", Value: "Listed as remote", Source: "job_posting"})
	}
	if job.EmploymentType != "" {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Employment type", Value: job.EmploymentType, Source: "job_posting"})
	}
	if job.Seniority != "" {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Seniority", Value: job.Seniority, Source: "job_posting"})
	}
	if pay := formatPay(job); pay != "" {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Pay listed", Value: pay, Source: "job_posting"})
	}
	if job.PostedAt != nil {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Posted", Value: job.PostedAt.UTC().Format("2 Jan 2006"), Source: "job_posting"})
	}
	if job.Deadline != nil {
		brief.Facts = append(brief.Facts, BriefFact{Label: "Listing deadline", Value: job.Deadline.UTC().Format("2 Jan 2006"), Source: "job_posting"})
	}
	if app.AppliedAt() != nil {
		brief.Facts = append(brief.Facts, BriefFact{Label: "You applied on", Value: app.AppliedAt().UTC().Format("2 Jan 2006"), Source: "application_record"})
	}

	// --- Role summary (facts only, no invented responsibilities) ---
	summaryParts := []string{}
	if title != "" && employer != "" {
		summaryParts = append(summaryParts, title+" at "+employer)
	} else if title != "" {
		summaryParts = append(summaryParts, title)
	} else if employer != "" {
		summaryParts = append(summaryParts, "Role at "+employer)
	}
	if loc := joinNonEmpty(", ", firstNonEmpty(job.City, job.Region), job.Country); loc != "" {
		summaryParts = append(summaryParts, loc)
	}
	if job.Remote {
		summaryParts = append(summaryParts, "remote")
	}
	if job.EmploymentType != "" {
		summaryParts = append(summaryParts, job.EmploymentType)
	}
	if len(summaryParts) == 0 {
		brief.RoleSummary = "Role details are limited: the application record has no job title or employer and no job posting was found."
		brief.MissingEvidence = append(brief.MissingEvidence, "No role summary was available; add the job title and employer or track the job posting.")
	} else {
		brief.RoleSummary = strings.Join(summaryParts, " · ")
		if strings.TrimSpace(job.Description) == "" {
			brief.RoleSummary += ". Based on your application record only; no full job posting description was available."
		}
	}
	if strings.TrimSpace(job.Description) == "" {
		brief.MissingEvidence = append(brief.MissingEvidence, "Full job posting description is not available; likely questions are generic inferences.")
	}

	// --- Company context ---
	if employer != "" {
		brief.CompanyContext = append(brief.CompanyContext, BriefFact{Label: "Employer (from job posting)", Value: employer, Source: "job_posting"})
	}
	if title != "" {
		brief.CompanyContext = append(brief.CompanyContext, BriefFact{Label: "Role advertised", Value: title, Source: "job_posting"})
	}
	if loc := joinNonEmpty(", ", firstNonEmpty(job.City, job.Region), job.Country); loc != "" {
		brief.CompanyContext = append(brief.CompanyContext, BriefFact{Label: "Work location", Value: loc, Source: "job_posting"})
	}
	if strings.TrimSpace(job.Description) != "" {
		desc := plainText(job.Description)
		if len([]rune(desc)) > 420 {
			desc = string([]rune(desc)[:420]) + "…"
		}
		brief.CompanyContext = append(brief.CompanyContext, BriefFact{Label: "From the job posting", Value: desc, Source: "job_posting"})
		brief.CompanyContextNote = "Employer context is limited to the job posting and your application record. No external company website or public profile was fetched, so no extra company facts are claimed."
	} else {
		brief.CompanyContextNote = "Employer context is limited: no job posting description or public company profile details are stored. No company facts were invented."
		brief.MissingEvidence = append(brief.MissingEvidence, "Employer context is limited to the application record; no public company profile or website was available.")
	}

	// --- Candidate facts ---
	if cand != nil {
		if cand.CurrentTitle != "" {
			brief.Facts = append(brief.Facts, BriefFact{Label: "Your current title", Value: cand.CurrentTitle, Source: "candidate_profile"})
		}
		if cand.YearsExperience > 0 {
			brief.Facts = append(brief.Facts, BriefFact{Label: "Years of experience", Value: itoa(cand.YearsExperience), Source: "candidate_profile"})
		}
		if skills := allCandidateSkills(cand); len(skills) > 0 {
			shown := skills
			if len(shown) > 12 {
				shown = shown[:12]
			}
			brief.Facts = append(brief.Facts, BriefFact{Label: "Your listed skills", Value: strings.Join(shown, ", "), Source: "candidate_profile"})
		}
		if len(cand.WorkHistory) > 0 {
			names := make([]string, 0, len(cand.WorkHistory))
			for _, w := range cand.WorkHistory {
				if s := joinNonEmpty(" at ", w.Title, w.Company); s != "" {
					names = append(names, s)
				}
			}
			if len(names) > 0 {
				if len(names) > 3 {
					names = names[:3]
				}
				brief.Facts = append(brief.Facts, BriefFact{Label: "Work history on your CV", Value: strings.Join(names, "; "), Source: "candidate_profile"})
			}
		}
	}
	if !candidateHasEvidence(cand) {
		brief.MissingEvidence = append(brief.MissingEvidence, "No CV or profile experience details were found; answer outlines use placeholders only.")
	}

	// --- Likely questions + grounded STAR outlines ---
	terms := salientTerms(job, cand)
	if len(terms) > 0 {
		brief.Inferences = append(brief.Inferences, BriefFact{
			Label:  "Likely evaluation areas (inference)",
			Value:  "Derived from terms in the job posting: " + strings.Join(terms, ", ") + ". These are not employer statements.",
			Source: "job_posting_keywords",
		})
	}
	if title != "" {
		q := "Why are you interested in the " + title + " role"
		if employer != "" {
			q += " at " + employer
		}
		q += "?"
		brief.LikelyQuestions = append(brief.LikelyQuestions, BriefQuestion{
			Question: q, Basis: "job_posting", Likelihood: "high",
			Evidence:      "From the advertised role " + title,
			AnswerOutline: buildOutline(cand, title),
		})
	}
	if cand != nil && cand.CurrentTitle != "" {
		brief.LikelyQuestions = append(brief.LikelyQuestions, BriefQuestion{
			Question: "Walk me through your experience as " + cand.CurrentTitle + " and how it relates to this role.",
			Basis:    "candidate_profile", Likelihood: "high",
			Evidence:      "Your profile lists current title: " + cand.CurrentTitle,
			AnswerOutline: buildOutline(cand, ""),
		})
	} else if title != "" {
		brief.LikelyQuestions = append(brief.LikelyQuestions, BriefQuestion{
			Question: "Which parts of your experience are most relevant to the " + title + " role?",
			Basis:    "inference", Likelihood: "high",
			Evidence:      "No candidate work history was available to ground a specific question.",
			GapNote:       "No CV/profile evidence is stored yet; answer using real examples from your own experience.",
			AnswerOutline: buildOutline(cand, ""),
		})
	}
	for _, term := range terms {
		evidence := sentenceWithTerm(job.Description, term)
		if evidence == "" {
			evidence = "Job posting mentions \"" + term + "\""
		} else {
			evidence = "Job posting: \"" + evidence + "\""
		}
		skills := matchingSkills(cand, term)
		entry := matchingWorkEntry(cand, term)
		gap := ""
		if len(skills) == 0 && entry == nil {
			gap = "No direct evidence of \"" + term + "\" was found in your CV/profile. Prepare a truthful example if you have one, or say you are still developing it — do not claim experience you do not have."
		} else if entry == nil {
			gap = "Your profile lists " + strings.Join(skills, ", ") + " but no specific work example for this term; fill in a real example and its outcome."
		}
		brief.LikelyQuestions = append(brief.LikelyQuestions, BriefQuestion{
			Question: "Tell me about your experience with " + term + ".",
			Basis:    "job_posting", Likelihood: "high",
			Evidence:      evidence,
			GapNote:       gap,
			AnswerOutline: buildOutline(cand, term),
		})
		if len(brief.LikelyQuestions) >= 8 {
			break
		}
	}
	// Add behavioural inference questions only to reach a useful minimum.
	generic := []struct{ q, why string }{
		{"Describe a time you solved a difficult problem at work.", "Common behavioural question (inference)."},
		{"Tell me about a time you worked with others to deliver a result.", "Common behavioural question (inference)."},
		{"How do you prioritise when several tasks are urgent?", "Common behavioural question (inference)."},
	}
	for _, g := range generic {
		if len(brief.LikelyQuestions) >= 6 {
			break
		}
		answered := false
		for _, existing := range brief.LikelyQuestions {
			if existing.Question == g.q {
				answered = true
				break
			}
		}
		if answered {
			continue
		}
		brief.LikelyQuestions = append(brief.LikelyQuestions, BriefQuestion{
			Question: g.q, Basis: "inference", Likelihood: "medium",
			Evidence:      g.why,
			AnswerOutline: buildOutline(cand, ""),
		})
	}
	if len(brief.LikelyQuestions) > 10 {
		brief.LikelyQuestions = brief.LikelyQuestions[:10]
	}
	for _, q := range brief.LikelyQuestions {
		if q.GapNote != "" {
			brief.MissingEvidence = append(brief.MissingEvidence, q.GapNote)
		}
	}
	if len(terms) == 0 && strings.TrimSpace(job.Description) == "" {
		brief.Inferences = append(brief.Inferences, BriefFact{
			Label:  "Likely questions (inference)",
			Value:  "Generated from generic interview templates because no job description was available; treat them as practice prompts, not employer questions.",
			Source: "inference",
		})
	}

	// --- Questions to ask ---
	roleLabel := title
	if roleLabel == "" {
		roleLabel = "this"
	}
	brief.QuestionsToAsk = append(brief.QuestionsToAsk,
		QuestionToAsk{Question: "What would success look like in the first 90 days of this " + roleLabel + " role?", Why: "Clarifies expectations and gives you a chance to connect your experience to them.", Basis: "inference"},
		QuestionToAsk{Question: "How is the team structured, and who would I work with most closely?", Why: "Shows interest in how the work gets done.", Basis: "inference"},
	)
	for i, term := range terms {
		if i >= 2 {
			break
		}
		brief.QuestionsToAsk = append(brief.QuestionsToAsk, QuestionToAsk{
			Question: "How does the team use " + term + " day to day?", Why: "Ties the question to a term actually in the job posting.", Basis: "job_posting",
		})
	}
	brief.QuestionsToAsk = append(brief.QuestionsToAsk, QuestionToAsk{
		Question: "What are the next steps and timeline in the hiring process?", Why: "Lets you plan follow-ups without guessing.", Basis: "inference",
	})

	// --- Logistics + checklist ---
	brief.Logistics = buildInterviewLogistics(in.Interview)
	brief.Checklist = buildChecklist(in.Interview, brief.Logistics)
	if loc := joinNonEmpty(", ", firstNonEmpty(job.City, job.Region), job.Country); loc != "" {
		brief.Checklist = append(brief.Checklist, "Review the work location ("+loc+") and plan your commute or set-up.")
	}
	if job.Deadline != nil {
		brief.Checklist = append(brief.Checklist, "Note the listing deadline ("+job.Deadline.UTC().Format("2 Jan 2006")+") if you still need to complete any step.")
	}

	brief.MissingEvidence = dedupeStrings(brief.MissingEvidence)
	if len(brief.MissingEvidence) == 0 {
		brief.MissingEvidence = append(brief.MissingEvidence, "No missing evidence detected in the stored data.")
	}
	return brief
}

func (a Application) AppliedAt() *time.Time {
	if a.SubmittedAt != nil {
		return a.SubmittedAt
	}
	if a.SubmissionConfirmedAt != nil {
		return a.SubmissionConfirmedAt
	}
	if a.Source == string(SourceStawiHire) {
		t := a.CreatedAt
		return &t
	}
	return nil
}

func buildInterviewLogistics(iv *InterviewContext) InterviewLogistics {
	out := InterviewLogistics{}
	if iv == nil {
		out.Missing = []string{
			"No interview date/time recorded. Add it to schedule timezone-aware reminders.",
			"No interview location or meeting link recorded.",
		}
		return out
	}
	out.StageType = iv.StageType
	out.Timezone = strings.TrimSpace(iv.Timezone)
	out.Location = strings.TrimSpace(iv.Location)
	out.MeetingLink = strings.TrimSpace(iv.MeetingLink)
	if iv.ScheduledAt != nil && !iv.ScheduledAt.IsZero() {
		t := iv.ScheduledAt.UTC()
		out.ScheduledAt = &t
		tz := strings.TrimSpace(iv.Timezone)
		if tz == "" {
			out.Missing = append(out.Missing, "Interview timezone was not recorded; the time is shown in UTC.")
		} else if loc, err := time.LoadLocation(tz); err != nil {
			out.Missing = append(out.Missing, "Interview timezone \""+tz+"\" was not recognised; the time is shown in UTC.")
		} else {
			t = t.In(loc)
		}
		out.LocalTime = t.Format("Mon, 2 Jan 2006 at 15:04 MST")
		if out.Timezone == "" {
			out.Timezone = "UTC"
		}
	} else {
		out.Missing = append(out.Missing, "Interview date/time is not set.")
	}
	if out.Timezone == "" {
		out.Timezone = "UTC"
		if iv.ScheduledAt == nil {
			out.Missing = append(out.Missing, "Interview timezone not recorded.")
		}
	}
	if out.Location == "" {
		out.Missing = append(out.Missing, "Interview location not recorded.")
	}
	if out.MeetingLink == "" {
		out.Missing = append(out.Missing, "Meeting link not recorded.")
	} else if !isHTTPURL(out.MeetingLink) {
		out.Missing = append(out.Missing, "Meeting link is not an http(s) link and was not included as clickable.")
	}
	if strings.TrimSpace(iv.Notes) != "" {
		out.StageType = firstNonEmpty(out.StageType, "other")
	}
	out.Missing = append(out.Missing, "Interview duration and interviewer contact were not recorded.")
	return out
}

func buildChecklist(iv *InterviewContext, log InterviewLogistics) []string {
	out := []string{}
	if iv == nil || iv.ScheduledAt == nil {
		out = append(out, "Add the interview date, time and timezone so Stawi can schedule reminders.")
	} else {
		out = append(out, "Confirm the interview time in "+log.Timezone+" and check it against your calendar.")
	}
	if log.MeetingLink != "" && isHTTPURL(log.MeetingLink) {
		out = append(out, "Open the meeting link ahead of time, test your camera/microphone and have a backup phone number ready.")
	} else {
		out = append(out, "Ask for the meeting link or joining instructions if you do not have them.")
	}
	if log.Location != "" {
		out = append(out, "Check how you will get to "+log.Location+" (or confirm the remote set-up) and arrive early.")
	} else {
		out = append(out, "Confirm whether the interview is in person, by phone or online, and where.")
	}
	out = append(out,
		"Re-read the job posting and note 2–3 real examples from your CV that match its key terms.",
		"Prepare answers using the STAR outlines in this brief; only claim experience you really have.",
		"Prepare 2–3 questions to ask the interviewer.",
		"Prepare a short thank-you message you can send yourself afterwards — Stawi never sends it for you.",
	)
	return dedupeStrings(out)
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func joinNonEmpty(sep string, values ...string) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, sep)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func formatPay(j *JobContext) string {
	if j == nil {
		return ""
	}
	cur := strings.TrimSpace(j.Currency)
	format := func(v *float64) string {
		if v == nil {
			return ""
		}
		return strings.TrimRight(strings.TrimRight(itoaFloat(*v), "0"), ".")
	}
	min, max := format(j.AmountMin), format(j.AmountMax)
	switch {
	case min != "" && max != "":
		return strings.TrimSpace(cur + " " + min + " – " + max)
	case max != "":
		return strings.TrimSpace(cur + " up to " + max)
	case min != "":
		return strings.TrimSpace(cur + " from " + min)
	default:
		return ""
	}
}

func itoaFloat(f float64) string {
	if f == float64(int64(f)) {
		return itoa(int(f))
	}
	// Two decimal places is enough for advertised pay snapshots.
	neg := f < 0
	if neg {
		f = -f
	}
	whole := int(f)
	frac := int((f-float64(whole))*100 + 0.5)
	s := itoa(whole) + "."
	if frac < 10 {
		s += "0"
	}
	s += itoa(frac)
	if neg {
		s = "-" + s
	}
	return s
}
