package sourcediscovery

import (
	"context"
	"net/http"
	"regexp"
	"strings"
)

// termsPaths are where sites keep their terms of use.
var termsPaths = []string{
	"/terms", "/terms-of-use", "/terms-and-conditions", "/terms-of-service",
	"/terms-conditions", "/legal", "/legal/terms", "/tos",
}

var (
	tagRe       = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>|<[^>]+>`)
	sentenceRe  = regexp.MustCompile(`[.!?;\n]+`)
	automatedRe = regexp.MustCompile(`(?i)\b(scrap(e|es|ed|ing|er|ers)|crawl(s|ed|er|ers|ing)?|spider(s|ing)?|robots?|data[- ]mining|harvest(s|ed|ing)?|automated (means|systems?|tools?|software|access|collection|queries|process(es)?|devices?|programs?))`)
	prohibitRe  = regexp.MustCompile(`(?i)\b(prohibit(s|ed)?|not (be )?(permitted|allowed)|forbid(s|den)?|may not|must not|shall not|will not|agree not to|you (may|must|shall) not|without (our |the )?(prior )?(express )?(written )?(consent|permission|authori[sz]ation))\b`)
	termsMarkRe = regexp.MustCompile(`(?i)\b(terms|conditions|agreement|legal)\b`)
)

// TermsChecker reads a site's terms of use, where it can find them, and
// reports whether they clearly forbid automated collection: a sentence that
// names scraping, crawling, robots or automated access together with a
// prohibition. Our rule is to add a source unless its terms clearly forbid
// it, so a site whose terms are not found is not refused for that.
type TermsChecker struct {
	// Fetcher must respect robots.txt: a terms page robots.txt disallows is
	// not read.
	Fetcher Fetcher
	Rewrite func(string) string
}

// Check returns the terms page read ("" when none was found) and the
// verdict (TermsNotFound, TermsNoRestriction or TermsForbidden).
func (t TermsChecker) Check(ctx context.Context, base string) (string, string) {
	rw := t.Rewrite
	if rw == nil {
		rw = func(s string) string { return s }
	}
	base = strings.TrimRight(base, "/")
	for _, p := range termsPaths {
		if ctx.Err() != nil {
			return "", TermsNotFound
		}
		page := base + p
		// A page robots.txt disallows (robots.ErrDisallowed) or that fails
		// is skipped like a missing one.
		body, status, err := t.Fetcher.Get(ctx, rw(page), nil)
		if err != nil {
			continue
		}
		if status != http.StatusOK || len(body) == 0 {
			continue
		}
		text := tagRe.ReplaceAllString(string(body), " ")
		if !termsMarkRe.MatchString(text) {
			continue // a page, but not a terms page (a soft 404 home page)
		}
		if TermsForbidAutomation(text) {
			return page, TermsForbidden
		}
		return page, TermsNoRestriction
	}
	return "", TermsNotFound
}

// TermsForbidAutomation reports whether text has a sentence that forbids
// scraping, crawling or other automated collection.
func TermsForbidAutomation(text string) bool {
	for _, s := range sentenceRe.Split(text, -1) {
		if automatedRe.MatchString(s) && prohibitRe.MatchString(s) {
			return true
		}
	}
	return false
}
