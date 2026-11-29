package destination

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Match thresholds. A destination is merged only when it is the same job:
// the titles agree and the employer is confirmed.
const (
	titleMatchMin       = 0.6
	titleStrongMatchMin = 0.85
	companyMatchMin     = 0.5
)

var genderTagRe = regexp.MustCompile(`(?i)\(\s*[mwfdx]\s*/\s*[mwfdx]\s*(/\s*[mwfdx]\s*)?\)|\b[mwfd]/[mwfd](/[mwfdx])?\b|\(all genders?\)|\(gn\)`)

var titleStop = map[string]bool{
	"the": true, "a": true, "an": true, "of": true, "and": true, "for": true, "in": true, "at": true, "to": true,
	"with": true, "on": true, "job": true, "jobs": true, "vacancy": true, "position": true, "role": true,
	"opening": true, "hiring": true, "urgent": true, "new": true, "remote": true, "hybrid": true, "onsite": true,
	"full": true, "time": true, "part": true, "contract": true, "permanent": true, "temporary": true,
}

var companySuffix = map[string]bool{
	"ltd": true, "limited": true, "inc": true, "incorporated": true, "llc": true, "llp": true, "plc": true,
	"gmbh": true, "ag": true, "sa": true, "sarl": true, "bv": true, "nv": true, "co": true, "company": true,
	"corp": true, "corporation": true, "group": true, "holdings": true, "holding": true, "the": true, "and": true,
	"pty": true, "pvt": true, "private": true, "se": true, "kg": true, "ug": true, "oy": true, "ab": true, "as": true,
	"international": true, "global": true, "africa": true, "careers": true, "jobs": true,
}

// tokens folds s (accents removed, lowercased) into alphanumeric words.
func tokens(s string) []string {
	s = norm.NFKD.String(strings.ToLower(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Mn, r):
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Fields(b.String())
}

func tokenSet(words []string, drop map[string]bool) map[string]bool {
	set := map[string]bool{}
	for _, w := range words {
		if !drop[w] {
			set[w] = true
		}
	}
	return set
}

// overlap is the larger of the Jaccard index and the share of the smaller
// set found in the larger ("Senior Engineer" vs "Senior Engineer - Nairobi").
func overlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	jac := float64(inter) / float64(union)
	small := min(len(a), len(b))
	cont := float64(inter) / float64(small)
	// Containment only counts when the smaller title is substantial: "Engineer"
	// is not the same job as "Principal Data Engineer".
	if small < 2 && max(len(a), len(b)) > 2 {
		cont = 0
	}
	return max(jac, cont*0.95)
}

// titleSimilarity compares two job titles (0..1), ignoring gender tags,
// filler words and punctuation.
func titleSimilarity(a, b string) float64 {
	a, b = genderTagRe.ReplaceAllString(a, " "), genderTagRe.ReplaceAllString(b, " ")
	return overlap(tokenSet(tokens(a), titleStop), tokenSet(tokens(b), titleStop))
}

// companyTokens are the distinctive words of an employer name.
func companyTokens(s string) map[string]bool { return tokenSet(tokens(s), companySuffix) }

// companyMatches reports whether two employer names name the same employer.
func companyMatches(a, b string) bool {
	ta, tb := companyTokens(a), companyTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return false
	}
	if overlap(ta, tb) >= companyMatchMin {
		return true
	}
	ja, jb := strings.Join(sortedKeys(ta), ""), strings.Join(sortedKeys(tb), "")
	return len(ja) >= 4 && len(jb) >= 4 && (strings.Contains(ja, jb) || strings.Contains(jb, ja))
}

// companyInHost reports whether the employer's name appears in the
// destination host or its first path segment (an ATS board slug:
// jobs.lever.co/acme).
func companyInHost(company, host, path string) bool {
	where := strings.ToLower(host + "/" + strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)[0])
	where = strings.NewReplacer("-", "", "_", "", ".", "").Replace(where)
	toks := companyTokens(company)
	joined := strings.Join(orderedTokens(company), "")
	if len(joined) >= 4 && strings.Contains(where, joined) {
		return true
	}
	for t := range toks {
		if len(t) >= 5 && strings.Contains(where, t) {
			return true
		}
	}
	// A board slug that abbreviates the name: "acmepay" for Acme Payments.
	for _, slug := range hostSlugs(host, path) {
		if len(slug) >= 5 && len(joined) >= 5 && strings.HasPrefix(joined, slug) {
			return true
		}
	}
	return false
}

// hostSlugs are the employer-identifying words of a destination: its host
// labels (minus www/jobs/careers and the public suffix) and first path
// segment.
func hostSlugs(host, path string) []string {
	var out []string
	labels := strings.Split(strings.ToLower(host), ".")
	for i, l := range labels {
		if i == len(labels)-1 || l == "www" || l == "jobs" || l == "careers" || l == "apply" || l == "boards" || l == "job-boards" {
			continue
		}
		out = append(out, strings.ReplaceAll(l, "-", ""))
	}
	if seg := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)[0]; seg != "" {
		out = append(out, strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(seg)))
	}
	return out
}

func orderedTokens(s string) []string {
	var out []string
	for _, w := range tokens(s) {
		if !companySuffix[w] {
			out = append(out, w)
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// MatchResult explains a match decision.
type MatchResult struct {
	OK     bool
	Reason string
	Title  float64
}

// matchListing decides whether the destination posting is the listing's
// job. The title must agree. The employer must be confirmed: by the
// destination's own employer name, else by its host or ATS board, else by
// the page text, and only a near-identical title is accepted on the page
// text alone.
func matchListing(listingTitle, listingCompany string, p *Posting, host, path, pageText string) MatchResult {
	ts := titleSimilarity(listingTitle, p.Title)
	if ts < titleMatchMin {
		return MatchResult{Reason: "title", Title: ts}
	}
	lc := strings.TrimSpace(listingCompany)
	if lc == "" || strings.EqualFold(lc, "unknown") || strings.EqualFold(lc, "confidential") {
		if ts >= titleStrongMatchMin {
			return MatchResult{OK: true, Reason: "title_only", Title: ts}
		}
		return MatchResult{Reason: "company_unknown", Title: ts}
	}
	if strings.TrimSpace(p.Company) != "" {
		if companyMatches(lc, p.Company) {
			return MatchResult{OK: true, Reason: "company", Title: ts}
		}
		// The destination names another employer: a recruiter posting for a
		// client, or a different job. Accept only if the listing's employer
		// owns the destination host.
		if companyInHost(lc, host, path) {
			return MatchResult{OK: true, Reason: "company_host", Title: ts}
		}
		return MatchResult{Reason: "company", Title: ts}
	}
	if companyInHost(lc, host, path) {
		return MatchResult{OK: true, Reason: "company_host", Title: ts}
	}
	if ts >= titleStrongMatchMin && companyInText(lc, pageText) {
		return MatchResult{OK: true, Reason: "company_text", Title: ts}
	}
	return MatchResult{Reason: "company_unverified", Title: ts}
}

func companyInText(company, text string) bool {
	joined := strings.Join(orderedTokens(company), " ")
	if len(joined) < 3 {
		return false
	}
	return strings.Contains(strings.Join(tokens(text), " "), joined)
}
