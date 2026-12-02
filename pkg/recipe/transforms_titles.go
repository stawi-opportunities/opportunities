package recipe

import (
	"regexp"
	"strings"
)

// Transforms for boards that publish jobs as articles. Registered here so
// the core registry in transforms.go stays the shared vocabulary.
func init() {
	transformRegistry["employer_from_title"] = func(s string, _ transformCtx) (string, error) {
		return employerFromTitle(s), nil
	}
	// strip_index_suffix drops a trailing advert index a portal appends to
	// a repeated post title ("Driver[2]", "Gender Officer [2]" on Kenya's
	// PSCIMS) so the title is the role alone.
	transformRegistry["strip_index_suffix"] = func(s string, _ transformCtx) (string, error) {
		return strings.TrimSpace(titleIndexSuffix.ReplaceAllString(s, "")), nil
	}
}

var (
	// titleIndexSuffix is a trailing "[2]" (strip_index_suffix).
	titleIndexSuffix = regexp.MustCompile(`\s*\[\d+\]\s*$`)
	// "4 Vacancies Open At Save the Children", "Internship Opportunities
	// Open At KenGen", "2 Posts Open At IFRC", "Job Opportunities At EAC".
	titleAtEmployer = regexp.MustCompile(`(?i)\b(?:vacancies|vacancy|opportunities|opportunity|posts?|positions?|jobs?|openings?|hiring|recruiting|recruitment)\s+(?:are\s+)?(?:now\s+)?(?:open\s+)?at\s+(?:the\s+)?(.+)$`)
	// "Safaricom Hiring Manager, Digital IT Audit", "KEMRI  Hiring",
	// "SBM Bank Kenya Announces 7 Job Vacancies", "PSC Announce The
	// Recruitment Of Interns".
	titleEmployerVerb = regexp.MustCompile(`(?i)^(.+?)\s+(?:is\s+|are\s+)?(?:hiring|announces?|recruiting|recruits|invites|seeks)\b`)
	// A trailing clause after the employer: " – Apply by 4 December",
	// " (2 Posts)", " In Nairobi".
	titleTail = regexp.MustCompile(`(?i)\s*(?:[–—|(]|\s-\s|\bin\s+(?:nairobi|mombasa|kisumu|nakuru|eldoret|kenya)\b).*$`)
	// A leading count or adjective that is not the employer ("10 ",
	// "New ", "Current ").
	titleNoise = regexp.MustCompile(`(?i)^(?:\d+\s+|new\s+|current\s+|latest\s+)+`)
	// A leading "Label:" before the employer ("Mega Recruitment: KDF Is
	// Hiring", "Urgent Hiring: ...").
	titleLabel = regexp.MustCompile(`^[^:]{1,40}:\s*`)
)

// titleStopWords name nobody: a result made only of them ("We Are
// Hiring", "Urgent Hiring", "Now Hiring") is no employer.
var titleStopWords = map[string]bool{
	"we": true, "are": true, "is": true, "now": true, "urgent": true, "urgently": true,
	"mega": true, "massive": true, "recruitment": true, "new": true, "job": true, "jobs": true,
	"vacancy": true, "vacancies": true, "latest": true, "current": true, "hiring": true,
	"apply": true, "the": true, "our": true, "client": true, "company": true, "employer": true,
	"opportunity": true, "opportunities": true, "career": true, "careers": true, "open": true,
	"immediate": true, "immediately": true, "still": true, "also": true, "who": true,
}

func onlyStopWords(s string) bool {
	for _, w := range strings.Fields(strings.ToLower(s)) {
		if !titleStopWords[strings.Trim(w, "!,.:;'")] {
			return false
		}
	}
	return true
}

// employerFromTitle reads the employer an article-style job post names in
// its title ("7 Vacancies Open At SBM Bank" → "SBM Bank", "Safaricom Hiring
// Manager, Digital IT Audit" → "Safaricom"). A title in neither shape gives
// "" (the listing then has no employer and is refused, never guessed).
func employerFromTitle(title string) string {
	title = strings.TrimSpace(wsRe.ReplaceAllString(title, " "))
	var emp string
	if m := titleAtEmployer.FindStringSubmatch(title); m != nil {
		emp = m[1]
	} else if m := titleEmployerVerb.FindStringSubmatch(titleLabel.ReplaceAllString(title, "")); m != nil {
		emp = m[1]
	}
	emp = titleTail.ReplaceAllString(emp, "")
	emp = strings.Trim(titleNoise.ReplaceAllString(strings.TrimSpace(emp), ""), " ,.:;-!")
	if len(strings.Fields(emp)) > 8 || onlyStopWords(emp) {
		return "" // a sentence or a stock phrase, not a name
	}
	return emp
}
