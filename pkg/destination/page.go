package destination

import (
	"bytes"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// doc is a parsed HTML page with its visible text.
type doc struct {
	url  *url.URL
	q    *goquery.Document
	text string // visible body text, whitespace collapsed
	raw  []byte
}

func parseDoc(p *Page) *doc {
	u, _ := url.Parse(p.URL)
	d := &doc{url: u, raw: p.Body}
	q, err := goquery.NewDocumentFromReader(bytes.NewReader(p.Body))
	if err != nil {
		// Unparseable HTML (e.g. nesting deeper than the parser's open-element
		// limit). Leave q nil: every reader of d.q treats nil as "no document".
		return d
	}
	d.q = q
	if len(q.Nodes) > 0 && q.Nodes[0] != nil {
		body := q.Find("body").Clone()
		body.Find("script,style,noscript,template,svg,iframe").Remove()
		d.text = strings.Join(strings.Fields(body.Text()), " ")
	}
	return d
}

func (d *doc) title() string {
	if d.q == nil || len(d.q.Nodes) == 0 {
		return ""
	}
	for _, sel := range []string{`meta[property="og:title"]`, `meta[name="twitter:title"]`} {
		if v, ok := d.q.Find(sel).First().Attr("content"); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if h1 := strings.TrimSpace(d.q.Find("h1").First().Text()); h1 != "" {
		return strings.Join(strings.Fields(h1), " ")
	}
	return strings.TrimSpace(d.q.Find("title").First().Text())
}

// Challenge / bot-wall markers. Detected so the fetch stops; never solved.
var challengeMarkers = []string{
	"challenges.cloudflare.com", "/cdn-cgi/challenge-platform", "cf-chl-", "cf_chl_opt",
	"<title>just a moment...</title>", "attention required! | cloudflare", "checking your browser before accessing",
	"_incapsula_resource", "request unsuccessful. incapsula", "px-captcha", "perimeterx",
	"captcha-delivery.com", "geo.captcha-delivery.com", "pardon our interruption", "ddos-guard",
	"sucuri website firewall", "awswaf", "akamai bot manager", "/_sec/cp_challenge",
}

var captchaMarkers = []string{"g-recaptcha", "h-captcha", "hcaptcha.com/1/api.js", "cf-turnstile", "recaptcha/api.js", "funcaptcha", "arkoselabs"}

var loginPathRe = regexp.MustCompile(`(?i)/(login|log-in|signin|sign-in|sign_in|signup|sign-up|register|auth|sso|oauth|session/new|users/sign_in|account/login|customer/sign-up|myaccount)(/|$|\?|\.)`)

var jsRequiredRe = regexp.MustCompile(`(?i)(enable|requires?|turn on|activate)\s+javascript|javascript (is )?(required|disabled)|you need to enable javascript`)

var interstitialRe = regexp.MustCompile(`(?i)(you are (now )?(being redirected|leaving)|you will be redirected|redirecting you|continue to (the )?(external|employer)|leaving (this|our) (site|website))`)

// detectTrap classifies a fetched page that cannot be used: a bot
// challenge or CAPTCHA wall, a login wall, a JavaScript-only shell or a
// redirect interstitial. "" means the page is usable.
func detectTrap(p *Page, d *doc) string {
	lower := strings.ToLower(string(p.Body[:min(len(p.Body), 256<<10)]))
	if strings.EqualFold(p.Header.Get("cf-mitigated"), "challenge") || p.Header.Get("x-datadome") != "" && p.Status == http.StatusForbidden {
		return TrapChallenge
	}
	for _, m := range challengeMarkers {
		if strings.Contains(lower, m) && len(d.text) < 3000 {
			return TrapChallenge
		}
	}
	if len(d.text) < 800 {
		for _, m := range captchaMarkers {
			if strings.Contains(lower, m) {
				return TrapCaptcha
			}
		}
	}
	if d.url != nil && loginPathRe.MatchString(d.url.Path) {
		return TrapLogin
	}
	if d.q != nil && d.q.Find(`input[type="password"]`).Length() > 0 && len(d.text) < 1500 {
		return TrapLogin
	}
	if len(d.text) < 600 && interstitialRe.MatchString(d.text) {
		return TrapInterstitial
	}
	if len(d.text) < 250 {
		noscript := ""
		if d.q != nil {
			noscript = d.q.Find("noscript").Text()
		}
		if jsRequiredRe.MatchString(noscript+" "+d.text) || strings.Count(lower, "<script") > 0 {
			return TrapJSRequired
		}
	}
	return ""
}

// closedPhrases are what job pages say once a posting is closed or gone.
var closedRe = regexp.MustCompile(`(?i)(no longer accepting applications|(this|the) (job|position|vacancy|posting|role|opening|requisition) (is )?(no longer (available|active|open|accepting)|has (been )?(closed|filled|expired|been removed))|(job|position|vacancy|posting) (has )?expired|applications? (are|is) (now )?closed|this job (posting )?is closed|the job you are looking for (is no longer|no longer exists|could not be found)|position has been filled|stellenanzeige ist nicht mehr|nicht mehr verfügbar|bereits besetzt|cette offre n'est plus disponible|l'offre (a expiré|n'est plus))`)

// closedSignal returns the closed phrase found in the page text, or "".
func closedSignal(d *doc) string {
	if m := closedRe.FindString(d.text); m != "" {
		return m
	}
	return ""
}

// applyCandidate is a link on a board's listing page that may lead to the
// job's destination.
type applyCandidate struct {
	url   string
	score int
}

var applyWordRe = regexp.MustCompile(`(?i)\b(apply|application|bewerben|bewerbung|postuler|candidater|company portal|employer('s)? (site|website)|original (posting|job))\b`)
var redirectorPathRe = regexp.MustCompile(`(?i)/(apply-now|apply|applynow|job-apply|redirect|redir|out|go|external|outbound|click|track|visit|jobclick|apply-external)(/|$|\?|-)`)
var hostInTextRe = regexp.MustCompile(`(?i)\b[a-z0-9-]+(\.[a-z0-9-]+)+\.[a-z]{2,}\b`)

// applyCandidates lists the links on a board page that can lead off the
// board to the job's destination, best first. Links back into the board,
// to social, share, mail and app-store hosts, and login or sign-up flows
// are excluded; a sign-up flow is reported through the login result so the
// caller can tell "board wants a login" from "no link found".
func applyCandidates(d *doc, boardDomain string) (cands []applyCandidate, loginOnly bool) {
	if d.q == nil || d.url == nil {
		return nil, false
	}
	seen := map[string]bool{}
	sawLogin := false
	d.q.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		href = strings.TrimSpace(href)
		if href == "" || strings.HasPrefix(href, "#") {
			return
		}
		lh := strings.ToLower(href)
		if strings.HasPrefix(lh, "javascript:") || strings.HasPrefix(lh, "mailto:") || strings.HasPrefix(lh, "tel:") {
			return
		}
		u, err := d.url.Parse(href)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return
		}
		host := u.Hostname()
		if isNonDestination(host) {
			return
		}
		if isBoilerplatePath(u.Path) {
			return
		}
		text := strings.Join(strings.Fields(a.Text()), " ")
		attrs := ""
		for _, at := range []string{"id", "class", "title", "aria-label", "data-action", "data-track", "rel"} {
			if v, ok := a.Attr(at); ok {
				attrs += " " + v
			}
		}
		appliesText := applyWordRe.MatchString(text + " " + attrs)
		external := domainOf(host) != boardDomain
		if loginPathRe.MatchString(u.Path) || strings.Contains(strings.ToLower(u.RawQuery), "returnurl=") {
			if appliesText {
				sawLogin = true
			}
			return
		}
		score := 0
		switch {
		case atsName(host) != "" && pathDepth(u.Path) >= 2:
			score += 6
		case external:
			score += 2
		}
		if appliesText {
			score += 3
		}
		if !external {
			// A link back into the board only counts when it is an apply
			// redirector (/apply-now/123, /jobs/x/apply, /out?...).
			if !redirectorPathRe.MatchString(u.Path) && !strings.Contains(strings.ToLower(u.Path), "/apply") {
				return
			}
			score += 2
			if m := hostInTextRe.FindString(text); m != "" && domainOf(m) != boardDomain {
				score += 2 // "Acme on careers.acme.com"
			}
		}
		if external && !appliesText && atsName(host) == "" {
			// An unlabeled external link (a sponsor, a footer partner) is
			// only a candidate when it sits in an apply block.
			if !inApplyBlock(a) {
				return
			}
			score++
		}
		key := u.String()
		if seen[key] || visitKey(u) == visitKey(d.url) {
			return
		}
		seen[key] = true
		cands = append(cands, applyCandidate{url: key, score: score})
	})
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	out := cands[:0]
	for _, c := range cands {
		if c.score >= 4 {
			out = append(out, c)
		}
	}
	return out, len(out) == 0 && sawLogin
}

// boilerplatePathRe matches site furniture: legal pages, help, blogs.
var boilerplatePathRe = regexp.MustCompile(`(?i)/(terms|tos|privacy|legal|imprint|impressum|cookies?|cookie-policy|about|about-us|help|faq|support|blog|press|contact|datenschutz|agb|mentions-legales|security|status|pricing|features|login|signup)(/|$|\.)`)

// isBoilerplatePath reports whether a link points at site furniture or a
// site's root, never a job posting.
func isBoilerplatePath(path string) bool {
	return pathDepth(path) == 0 || boilerplatePathRe.MatchString(path)
}

func pathDepth(path string) int {
	return len(strings.FieldsFunc(path, func(r rune) bool { return r == '/' }))
}

// inApplyBlock reports whether a sits inside an element whose id or class
// names an application section.
func inApplyBlock(a *goquery.Selection) bool {
	found := false
	a.ParentsFiltered("*").EachWithBreak(func(i int, p *goquery.Selection) bool {
		if i > 6 {
			return false
		}
		id, _ := p.Attr("id")
		class, _ := p.Attr("class")
		if applyWordRe.MatchString(id+" "+class) || strings.Contains(strings.ToLower(id+" "+class), "apply") {
			found = true
			return false
		}
		return true
	})
	return found
}
