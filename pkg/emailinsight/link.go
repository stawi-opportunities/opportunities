package emailinsight

import (
	"encoding/json"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Link methods stored on a Signal. An empty method means the message was left
// unlinked: deterministic linking never guesses when evidence is missing,
// conflicting or ambiguous.
const (
	LinkMethodNone           = ""
	LinkMethodThread         = "thread_continuity"
	LinkMethodSenderDomain   = "sender_domain"
	LinkMethodRoleTitle      = "role_title"
	LinkMethodEmployer       = "employer"
	linkScoreThreshold       = 0.50
	linkAmbiguityMargin      = 0.20
	linkRoleSimilarityMin    = 0.60
	linkTimingSkew           = 15 * time.Minute
	linkSenderWeight         = 0.50
	linkRoleWeight           = 0.55
	linkEmployerWeight       = 0.20
	linkTimingWeight         = 0.10
	linkThreadConfidence     = 0.95
	linkEvidenceApplications = "applications_considered"
)

// LinkDecision is the deterministic result of linking one message to the
// candidate's own applications. Evidence contains only derived metadata:
// booleans, scores, counts and timing — never a sender address or message body.
type LinkDecision struct {
	ApplicationID string
	OpportunityID string
	Method        string
	Confidence    float64
	Evidence      map[string]any
	EvidenceJSON  string
}

// LinkInput is the bounded metadata the deterministic linker needs. Sender
// domain is derived metadata; raw sender addresses and bodies are never passed
// into the stored evidence.
type LinkInput struct {
	Applications             []CandidateApplication
	SenderDomain             string
	ThreadID                 string
	ThreadLinkedApplications []string
	LLMApplicationID         string
	EmailRole                string
	EmailEmployer            string
	Subject                  string
	ReceivedAt               time.Time
}

type scoredApplication struct {
	app           CandidateApplication
	score         float64
	roleSim       float64
	senderMatch   bool
	employerMatch bool
	timing        string
}

// ResolveApplicationLink validates, overrides or augments the classifier's
// application guess using deterministic evidence: thread continuity, sender
// domain, role-title similarity, employer match and timing after the
// application. It returns an empty ApplicationID when no single application is
// clearly supported (fail closed; no guessed link).
func ResolveApplicationLink(in LinkInput) LinkDecision {
	evidence := map[string]any{
		linkEvidenceApplications:    len(in.Applications),
		"thread_continuity":         false,
		"sender_domain_match":       false,
		"role_similarity":           0.0,
		"employer_match":            false,
		"timing":                    "unknown",
		"timing_after_application":  false,
		"llm_suggestion_valid":      false,
		"llm_suggestion_matched":    false,
		"llm_suggestion_overridden": false,
		"llm_suggestion_rejected":   false,
		"llm_suggestion_ignored":    false,
		"ambiguous":                 false,
		"eligible_applications":     0,
		"unlinked_reason":           "",
	}
	decision := &LinkDecision{Method: LinkMethodNone, Evidence: evidence}
	finish := func() LinkDecision {
		if decision.EvidenceJSON == "" {
			decision.EvidenceJSON = encodeLinkEvidence(evidence)
		}
		return *decision
	}
	unlink := func(reason string) LinkDecision {
		decision.ApplicationID = ""
		decision.OpportunityID = ""
		decision.Method = LinkMethodNone
		decision.Confidence = 0
		evidence["unlinked_reason"] = reason
		return finish()
	}

	appsByID := make(map[string]CandidateApplication, len(in.Applications))
	for _, app := range in.Applications {
		if id := strings.TrimSpace(app.ApplicationID); id != "" {
			appsByID[id] = app
		}
	}
	llmID := strings.TrimSpace(in.LLMApplicationID)
	if llmID != "" {
		if _, ok := appsByID[llmID]; ok {
			evidence["llm_suggestion_valid"] = true
		} else {
			evidence["llm_suggestion_rejected"] = true
		}
	}
	if len(in.Applications) == 0 {
		return unlink("no_candidate_applications")
	}

	roleText := strings.TrimSpace(in.EmailRole)
	if roleText == "" {
		roleText = strings.TrimSpace(in.Subject)
	}

	// Thread continuity is the strongest deterministic link: an earlier
	// message in the same candidate/connection thread already linked to one
	// application. Conflicting thread links fail closed.
	threadIDs := uniqueNonEmpty(in.ThreadLinkedApplications)
	if len(threadIDs) > 1 {
		evidence["thread_ambiguous"] = true
		evidence["ambiguous"] = true
		return unlink("ambiguous_thread_links")
	}
	if len(threadIDs) == 1 {
		if app, ok := appsByID[threadIDs[0]]; ok {
			timing := timingFor(app, in.ReceivedAt)
			evidence["thread_continuity"] = true
			evidence["timing"] = timing
			evidence["timing_after_application"] = timing == "after"
			if timing == "before" {
				return unlink("before_application")
			}
			roleSim := round4(titleSimilarity(roleText, app.Title))
			senderMatch := senderDomainMatchesApplication(in.SenderDomain, app)
			employerMatch := employerNamesMatch(in.EmailEmployer, app.Employer)
			evidence["role_similarity"] = roleSim
			evidence["sender_domain_match"] = senderMatch
			evidence["employer_match"] = employerMatch
			score := linkThreadConfidence
			if roleSim >= linkRoleSimilarityMin {
				score += 0.05
			}
			decision.ApplicationID = app.ApplicationID
			decision.OpportunityID = app.OpportunityID
			decision.Method = LinkMethodThread
			decision.Confidence = round4(math.Min(1, score))
			if llmID != "" && evidence["llm_suggestion_valid"] == true {
				if llmID == app.ApplicationID {
					evidence["llm_suggestion_matched"] = true
				} else {
					evidence["llm_suggestion_overridden"] = true
				}
			}
			return finish()
		}
		// The thread previously linked to an application that is no longer in
		// the candidate's current applications: ignore that stale link and let
		// deterministic evidence decide, rather than guessing from history.
	}

	scored := make([]scoredApplication, 0, len(in.Applications))
	beforeCount := 0
	for _, app := range in.Applications {
		timing := timingFor(app, in.ReceivedAt)
		if timing == "before" {
			beforeCount++
			continue
		}
		roleSim := titleSimilarity(roleText, app.Title)
		senderMatch := senderDomainMatchesApplication(in.SenderDomain, app)
		employerMatch := employerNamesMatch(in.EmailEmployer, app.Employer)
		score := 0.0
		if roleSim >= linkRoleSimilarityMin {
			score += linkRoleWeight * roleSim
		}
		if senderMatch {
			score += linkSenderWeight
		}
		if employerMatch {
			score += linkEmployerWeight
		}
		if timing == "after" {
			score += linkTimingWeight
		}
		if score > 1 {
			score = 1
		}
		scored = append(scored, scoredApplication{
			app: app, score: round4(score), roleSim: roleSim,
			senderMatch: senderMatch, employerMatch: employerMatch, timing: timing,
		})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].app.ApplicationID < scored[j].app.ApplicationID
	})

	eligible := make([]scoredApplication, 0, len(scored))
	for _, c := range scored {
		if c.score >= linkScoreThreshold {
			eligible = append(eligible, c)
		}
	}
	evidence["eligible_applications"] = len(eligible)
	if len(eligible) == 0 {
		if len(in.Applications) > 0 && beforeCount == len(in.Applications) {
			evidence["timing"] = "before"
			if evidence["llm_suggestion_valid"] == true {
				evidence["llm_suggestion_ignored"] = true
			}
			return unlink("before_application")
		}
		if beforeCount > 0 {
			evidence["timing"] = "before"
		} else if len(scored) > 0 {
			evidence["timing"] = scored[0].timing
		}
		if evidence["llm_suggestion_valid"] == true {
			evidence["llm_suggestion_ignored"] = true
		}
		return unlink("insufficient_deterministic_evidence")
	}
	if len(eligible) > 1 {
		if eligible[0].score-eligible[1].score < linkAmbiguityMargin {
			evidence["ambiguous"] = true
			evidence["timing"] = eligible[0].timing
			evidence["role_similarity"] = round4(eligible[0].roleSim)
			evidence["sender_domain_match"] = eligible[0].senderMatch
			evidence["employer_match"] = eligible[0].employerMatch
			if evidence["llm_suggestion_valid"] == true {
				evidence["llm_suggestion_ignored"] = true
			}
			return unlink("ambiguous_multiple_applications")
		}
	}
	winner := eligible[0]
	var method string
	switch {
	case winner.senderMatch:
		method = LinkMethodSenderDomain
	case winner.roleSim >= linkRoleSimilarityMin:
		method = LinkMethodRoleTitle
	case winner.employerMatch:
		method = LinkMethodEmployer
	default:
		method = LinkMethodNone
	}
	decision.ApplicationID = winner.app.ApplicationID
	decision.OpportunityID = winner.app.OpportunityID
	decision.Method = method
	decision.Confidence = winner.score
	evidence["role_similarity"] = round4(winner.roleSim)
	evidence["sender_domain_match"] = winner.senderMatch
	evidence["employer_match"] = winner.employerMatch
	evidence["timing"] = winner.timing
	evidence["timing_after_application"] = winner.timing == "after"
	if llmID != "" && evidence["llm_suggestion_valid"] == true {
		if llmID == winner.app.ApplicationID {
			evidence["llm_suggestion_matched"] = true
		} else {
			evidence["llm_suggestion_overridden"] = true
		}
	}
	return finish()
}

func encodeLinkEvidence(evidence map[string]any) string {
	if len(evidence) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func uniqueNonEmpty(items []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func timingFor(app CandidateApplication, receivedAt time.Time) string {
	if app.AppliedAt.IsZero() || receivedAt.IsZero() {
		return "unknown"
	}
	if receivedAt.Before(app.AppliedAt.Add(-linkTimingSkew)) {
		return "before"
	}
	return "after"
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

var titleStopWords = map[string]struct{}{
	"a": {}, "an": {}, "and": {}, "at": {}, "by": {}, "for": {}, "from": {},
	"in": {}, "of": {}, "on": {}, "or": {}, "the": {}, "to": {}, "with": {},
	"job": {}, "role": {}, "position": {}, "vacancy": {}, "opportunity": {},
}

var emailSubjectNoiseWords = map[string]struct{}{
	"about": {}, "application": {}, "applied": {}, "apply": {}, "assessment": {},
	"candidate": {}, "candidacy": {}, "career": {}, "dear": {}, "fw": {}, "fwd": {},
	"hello": {}, "hi": {}, "interview": {}, "interviews": {}, "invitation": {},
	"invite": {}, "next": {}, "offer": {}, "our": {}, "please": {}, "re": {},
	"regarding": {}, "screening": {}, "step": {}, "steps": {}, "task": {},
	"test": {}, "thank": {}, "thanks": {}, "update": {}, "updates": {},
	"your": {}, "you": {}, "we": {},
}

func titleTokens(s string, stripEmailNoise bool) []string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, 6)
	for _, token := range strings.Fields(b.String()) {
		if len(token) < 2 {
			continue
		}
		if _, stop := titleStopWords[token]; stop {
			continue
		}
		if stripEmailNoise {
			if _, noise := emailSubjectNoiseWords[token]; noise {
				continue
			}
		}
		if _, dup := seen[token]; dup {
			continue
		}
		seen[token] = struct{}{}
		out = append(out, token)
	}
	sort.Strings(out)
	return out
}

// titleSimilarity compares an email role/subject against an application title
// deterministically (0..1). It removes generic email wording such as
// "interview invitation" before comparing role tokens.
func titleSimilarity(emailRole, appTitle string) float64 {
	a := titleTokens(emailRole, true)
	b := titleTokens(appTitle, false)
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	bSet := make(map[string]struct{}, len(b))
	for _, token := range b {
		bSet[token] = struct{}{}
	}
	common := 0
	for _, token := range a {
		if _, ok := bSet[token]; ok {
			common++
		}
	}
	if common == 0 {
		return 0
	}
	if len(a) == len(b) && common == len(a) {
		return 1
	}
	union := len(a) + len(b) - common
	jaccard := float64(common) / float64(union)
	minLen := len(a)
	if len(b) < minLen {
		minLen = len(b)
	}
	containment := float64(common) / float64(minLen)
	score := math.Max(jaccard, 0.9*containment)
	if len(a) == 1 || len(b) == 1 {
		score *= 0.85
	}
	if score > 1 {
		score = 1
	}
	return score
}

var employerLegalSuffixes = map[string]struct{}{
	"ltd": {}, "limited": {}, "plc": {}, "inc": {}, "incorporated": {}, "llc": {},
	"corp": {}, "corporation": {}, "co": {}, "company": {}, "gmbh": {}, "ag": {},
	"sa": {}, "sas": {}, "bv": {}, "nv": {}, "llp": {}, "kg": {}, "pty": {},
	"group": {}, "holdings": {},
}

func companyWords(name string) []string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Fields(b.String())
}

func employerDomainLabels(name string) []string {
	words := companyWords(name)
	if len(words) == 0 {
		return nil
	}
	stripped := make([]string, 0, len(words))
	for _, word := range words {
		if _, suffix := employerLegalSuffixes[word]; suffix {
			continue
		}
		stripped = append(stripped, word)
	}
	full := strings.Join(words, "")
	short := strings.Join(stripped, "")
	out := make([]string, 0, 2)
	if len(short) >= 3 {
		out = append(out, short)
	}
	if full != short && len(full) >= 3 {
		out = append(out, full)
	}
	return out
}

func employerNamesMatch(a, b string) bool {
	variantsA := employerDomainLabels(a)
	variantsB := employerDomainLabels(b)
	if len(variantsA) == 0 || len(variantsB) == 0 {
		return false
	}
	for _, left := range variantsA {
		for _, right := range variantsB {
			if left == right && len(left) >= 3 {
				return true
			}
		}
	}
	return false
}

// freeMailDomains are consumer mailbox providers: a message from one of these
// domains can never be attributed to an employer by domain matching.
var freeMailDomains = map[string]struct{}{
	"gmail.com": {}, "googlemail.com": {}, "yahoo.com": {}, "yahoo.co.uk": {},
	"yahoo.co.ke": {}, "outlook.com": {}, "hotmail.com": {}, "live.com": {},
	"icloud.com": {}, "me.com": {}, "mac.com": {}, "proton.me": {},
	"protonmail.com": {}, "gmx.com": {}, "gmx.net": {}, "mail.com": {},
	"fastmail.com": {}, "zoho.com": {}, "aol.com": {}, "ymail.com": {},
}

func isFreeMailDomain(domain string) bool {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if _, ok := freeMailDomains[domain]; ok {
		return true
	}
	labels := strings.Split(domain, ".")
	if len(labels) >= 2 {
		_, ok := freeMailDomains[labels[len(labels)-2]+"."+labels[len(labels)-1]]
		return ok
	}
	return false
}

// twoLevelPublicSuffixes keeps registrable-domain extraction honest for common
// East African and international suffixes (acme.co.ke -> acme).
var twoLevelPublicSuffixes = map[string]struct{}{
	"co.ke": {}, "co.ug": {}, "co.tz": {}, "co.rw": {}, "co.za": {},
	"co.uk": {}, "org.uk": {}, "ac.uk": {}, "com.ng": {}, "com.gh": {},
	"com.au": {}, "co.nz": {}, "com.br": {}, "com.pk": {}, "com.eg": {},
	"com.et": {}, "co.in": {}, "com.my": {}, "com.sg": {},
}

func registrableLabel(domain string) string {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	parts := strings.Split(domain, ".")
	parts = removeEmpty(parts)
	if len(parts) == 0 {
		return ""
	}
	if len(parts) < 2 {
		return parts[0]
	}
	suffixLen := 1
	if len(parts) >= 3 {
		lastTwo := parts[len(parts)-2] + "." + parts[len(parts)-1]
		if _, ok := twoLevelPublicSuffixes[lastTwo]; ok {
			suffixLen = 2
		}
	}
	idx := len(parts) - suffixLen - 1
	if idx < 0 {
		idx = 0
	}
	return parts[idx]
}

func removeEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func isKnownATSDomain(domain string) bool {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if domain == "" {
		return false
	}
	for _, known := range knownATSCompanyDomains {
		if domain == known || strings.HasSuffix(domain, "."+known) {
			return true
		}
	}
	return false
}

func employerDomainMatches(domain, employer string) bool {
	if domain == "" || isFreeMailDomain(domain) {
		return false
	}
	root := registrableLabel(domain)
	if root == "" {
		return false
	}
	for _, label := range employerDomainLabels(employer) {
		if root == label {
			return true
		}
	}
	return false
}

func urlDomain(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" {
		return ""
	}
	return host
}

func applicationDomains(app CandidateApplication) []string {
	out := make([]string, 0, 2)
	for _, raw := range []string{app.JobURL, app.ApplyURL} {
		host := urlDomain(raw)
		if host == "" || isFreeMailDomain(host) {
			continue
		}
		if !containsString(out, host) {
			out = append(out, host)
		}
	}
	return out
}

func sameRegistrableDomain(a, b string) bool {
	if a == "" || b == "" || isFreeMailDomain(a) || isFreeMailDomain(b) {
		return false
	}
	left := registrableLabel(a)
	right := registrableLabel(b)
	return left != "" && left == right
}

// senderDomainMatchesApplication matches the derived sender domain against
// the application's own job/apply URL domains or its employer-derived domain.
// It never matches consumer mailbox domains, substrings, or unknown ATS
// domains to an employer (ATS domains only match the same domain recorded on
// the application's own URL).
func senderDomainMatchesApplication(domain string, app CandidateApplication) bool {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if domain == "" || isFreeMailDomain(domain) {
		return false
	}
	for _, appDomain := range applicationDomains(app) {
		if sameRegistrableDomain(domain, appDomain) {
			return true
		}
	}
	if isKnownATSDomain(domain) {
		return false
	}
	return employerDomainMatches(domain, app.Employer)
}
