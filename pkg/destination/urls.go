// Package destination enriches a board listing from its final destination:
// the employer's own job page or ATS posting that the board (aggregator)
// links to. It resolves the destination politely (public addresses only,
// robots.txt, per-host spacing, the crawler's honest user agent, a strict
// hop cap), stops at traps it detects (challenge and CAPTCHA pages, login
// walls, JavaScript-only shells, interstitials, redirect loops, shortener
// chains, infinite parameter spaces) instead of trying to get past them,
// extracts the job preferring structured data (JSON-LD, microdata, public
// ATS APIs) over readable-content and, last, a bounded LLM pass, and merges
// the result into the listing only when the destination is the same job.
package destination

import (
	"net/url"
	"sort"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// RegistrableDomain is the eTLD+1 of a URL's host ("jobs.example.co.ke" ->
// "example.co.ke"), lowercased; the host itself when it has no public
// suffix (an IP, a single label).
func RegistrableDomain(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return domainOf(u.Hostname())
}

func domainOf(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return ""
	}
	d, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return host
	}
	return d
}

// shortenerDomains are URL shorteners and click redirectors. A chain of more
// than Config.MaxShorteners of them is treated as a trap.
var shortenerDomains = map[string]bool{
	"bit.ly": true, "bitly.com": true, "t.co": true, "tinyurl.com": true, "goo.gl": true,
	"ow.ly": true, "buff.ly": true, "lnkd.in": true, "rebrand.ly": true, "cutt.ly": true,
	"is.gd": true, "shorturl.at": true, "rb.gy": true, "tiny.cc": true, "t.ly": true,
	"bl.ink": true, "short.io": true, "s.id": true, "trib.al": true, "dlvr.it": true,
	"shorte.st": true, "adf.ly": true, "linktr.ee": true,
}

func isShortener(host string) bool { return shortenerDomains[domainOf(host)] }

// atsDomains are hosted ATS and employer career platforms: a link to one is
// almost always the real posting.
var atsDomains = map[string]string{
	"greenhouse.io":       "greenhouse",
	"lever.co":            "lever",
	"workable.com":        "workable",
	"smartrecruiters.com": "smartrecruiters",
	"ashbyhq.com":         "ashby",
	"bamboohr.com":        "bamboohr",
	"recruitee.com":       "recruitee",
	"teamtailor.com":      "teamtailor",
	"personio.de":         "personio",
	"personio.com":        "personio",
	"myworkdayjobs.com":   "workday",
	"join.com":            "join",
	"breezy.hr":           "breezy",
	"applytojob.com":      "jazzhr",
	"zohorecruit.com":     "zohorecruit",
	"zohorecruit.eu":      "zohorecruit",
	"successfactors.com":  "successfactors",
	"successfactors.eu":   "successfactors",
	"taleo.net":           "taleo",
	"icims.com":           "icims",
	"jobvite.com":         "jobvite",
	"rippling-ats.com":    "rippling",
	"pinpointhq.com":      "pinpoint",
	"freshteam.com":       "freshteam",
	"oraclecloud.com":     "oracle",
	"mcidirecthire.com":   "mcidirecthire",
	"simplify.hr":         "simplifyhr",
	"talentlyft.com":      "talentlyft",
	"jobs.ac.uk":          "jobsacuk",
}

// atsName returns the platform name of an ATS host, or "".
func atsName(host string) string { return atsDomains[domainOf(host)] }

// ATSPlatform returns the detected ATS platform name for rawURL (for example
// "greenhouse", "lever", "workday"), or "" when it is not a known ATS host.
func ATSPlatform(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return atsName(u.Hostname())
}

// IsATSURL reports whether rawURL is on a known ATS platform.
func IsATSURL(rawURL string) bool { return ATSPlatform(rawURL) != "" }

// nonDestinationDomains are never a job's destination: social networks,
// share widgets, mail, app stores, maps and the like.
var nonDestinationDomains = map[string]bool{
	"facebook.com": true, "twitter.com": true, "x.com": true, "linkedin.com": true, "instagram.com": true,
	"whatsapp.com": true, "wa.me": true, "t.me": true, "telegram.me": true, "telegram.org": true,
	"youtube.com": true, "tiktok.com": true, "pinterest.com": true, "reddit.com": true,
	"google.com": true, "gmail.com": true, "yahoo.com": true, "outlook.com": true, "live.com": true,
	"apple.com": true, "microsoft.com": true, "mozilla.org": true, "play.google.com": true,
	"addtoany.com": true, "sharethis.com": true, "gravatar.com": true, "wordpress.org": true,
	"googletagmanager.com": true, "doubleclick.net": true, "cloudflare.com": true,
	"glassdoor.com": true, "indeed.com": true, "trustpilot.com": true,
}

func isNonDestination(host string) bool { return nonDestinationDomains[domainOf(host)] }

// trackingParams are query parameters that only identify a referral or
// campaign. They are removed from a public apply URL.
var trackingParams = map[string]bool{
	"gclid": true, "fbclid": true, "msclkid": true, "dclid": true, "yclid": true, "igshid": true,
	"mc_cid": true, "mc_eid": true, "_hsenc": true, "_hsmi": true, "trk": true, "trackingid": true,
	"gh_src": true, "lever-source": true, "lever-origin": true, "lever-source[]": true,
	"referer": true, "referrer": true, "src_ref": true, "share_source": true,
}

// hostTrackingParams are tracking parameters specific to one platform (a
// generic "pid" or "source" can be meaningful elsewhere).
var hostTrackingParams = map[string]map[string]bool{
	"join.com":            {"pid": true},
	"smartrecruiters.com": {"trid": true, "dcr_ci": true},
	"workable.com":        {"source": true},
	"recruitee.com":       {"source": true},
	"lever.co":            {"source": true},
}

// CleanURL drops the fragment and tracking parameters (utm_*, click IDs,
// platform referral tags) from rawURL and orders the remaining query, so
// the same posting always gets the same public apply URL. It returns ""
// for anything but an absolute http(s) URL.
func CleanURL(rawURL string) string { return CleanURLFrom(rawURL, "") }

// CleanURLFrom is CleanURL that also drops parameters naming the board the
// link came from (?source=Arbeitnow, ?ref=myjobmag): referral tags.
func CleanURLFrom(rawURL, boardDomain string) string {
	boardLabel := ""
	if l, _, ok := strings.Cut(boardDomain, "."); ok && len(l) >= 4 {
		boardLabel = strings.ToLower(l)
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	u.Fragment, u.RawFragment = "", ""
	u.Host = strings.ToLower(u.Host)
	q := u.Query()
	extra := hostTrackingParams[domainOf(u.Hostname())]
	for k := range q {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || trackingParams[lk] || extra[lk] {
			q.Del(k)
			continue
		}
		if boardLabel != "" && strings.Contains(strings.ToLower(q.Get(k)), boardLabel) && len(q.Get(k)) <= 40 {
			q.Del(k)
		}
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, v := range q[k] {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	u.RawQuery = b.String()
	return u.String()
}

// Limits on a URL before it is treated as an infinite parameter space
// (session IDs, calendar or faceted-search crawler traps).
const (
	maxQueryParams   = 25
	maxQueryBytes    = 1024
	maxPathSegments  = 20
	maxRepeatSegment = 3
)

// isParameterSpace reports whether u looks like a crawler trap: very many
// or very long query parameters, or a path that repeats one segment.
func isParameterSpace(u *url.URL) bool {
	if len(u.RawQuery) > maxQueryBytes {
		return true
	}
	if n := len(u.Query()); n > maxQueryParams {
		return true
	}
	segs := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(segs) > maxPathSegments {
		return true
	}
	seen := map[string]int{}
	for _, s := range segs {
		if s == "" {
			continue
		}
		seen[s]++
		if seen[s] > maxRepeatSegment {
			return true
		}
	}
	return false
}

// visitKey identifies a URL for redirect-loop detection: lowercased host,
// no fragment, default port dropped.
func visitKey(u *url.URL) string {
	c := *u
	c.Fragment, c.RawFragment = "", ""
	c.Host = strings.ToLower(c.Host)
	c.Host = strings.TrimSuffix(strings.TrimSuffix(c.Host, ":443"), ":80")
	return c.String()
}
