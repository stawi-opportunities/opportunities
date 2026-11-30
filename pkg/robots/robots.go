// Package robots parses robots.txt and answers whether a crawler may fetch
// a URL: User-agent groups, Allow and Disallow with Google's '*' and '$'
// pattern syntax, matched against path plus query (RFC 9309). Cache keeps
// the parsed rules per host so the crawler can check every fetch.
//
// The parser is written here rather than taken from a library: the module
// had none, the grammar needed (groups, longest match, '*' and '$',
// merged groups, a 500 KiB cap) is about a hundred lines, and the
// behaviour the crawler relies on (unreachable means disallow, 4xx means
// allow) is pinned by this package's tests instead of a dependency's.
package robots

import (
	"bufio"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MaxBodyBytes is how much of a robots.txt is parsed (RFC 9309 asks
// crawlers to parse at least 500 KiB).
const MaxBodyBytes = 512 * 1024

// Rules are the Allow and Disallow patterns that apply to one crawler.
// The zero value allows everything.
type Rules struct {
	disallow []string
	allow    []string
	// denyAll marks rules synthesised for an unreachable robots.txt.
	denyAll bool
	// unreachable marks rules synthesised because robots.txt could not be
	// read (5xx, 429, network): the host is closed, but as a failure, not
	// as the site's choice.
	unreachable bool
	// rateLimited marks rules synthesised because robots.txt answered 429.
	rateLimited bool
	// crawlDelay is the group's Crawl-delay (capped at MaxCrawlDelay).
	crawlDelay time.Duration
}

// MaxCrawlDelay caps the Crawl-delay the crawler applies from robots.txt
// on its own: a site asking for more than two minutes between requests is
// still crawled two minutes apart, so a source seeded on such a site must
// set its recipe's delay_ms to the full delay (which has no cap). The run
// lease keeps this much slack over a slice (a page may wait this long).
const MaxCrawlDelay = 2 * time.Minute

// CrawlDelay is the Crawl-delay the chosen group asks for (zero when none).
// Crawl-delay is not part of RFC 9309, but the crawler honours it as a
// minimum spacing between requests to the host, capped at MaxCrawlDelay.
func (r Rules) CrawlDelay() time.Duration { return r.crawlDelay }

// parseCrawlDelay reads a Crawl-delay value in seconds (fractions allowed);
// anything unreadable or not positive is ignored.
func parseCrawlDelay(val string) time.Duration {
	secs, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
	if err != nil || secs <= 0 || math.IsNaN(secs) || math.IsInf(secs, 0) {
		return 0
	}
	if secs >= MaxCrawlDelay.Seconds() {
		return MaxCrawlDelay
	}
	return time.Duration(secs * float64(time.Second))
}

// AllowAll is the rule set for a site without robots.txt.
func AllowAll() Rules { return Rules{} }

// DisallowAll is the rule set for a site whose robots.txt could not be
// read (RFC 9309 section 2.3.1.4: assume complete disallow).
func DisallowAll() Rules { return Rules{denyAll: true} }

// unreachableRules closes a host whose robots.txt could not be read.
func unreachableRules() Rules { return Rules{denyAll: true, unreachable: true} }

// rateLimitedRules close a host whose robots.txt answered 429.
func rateLimitedRules() Rules { return Rules{denyAll: true, rateLimited: true} }

// RateLimited reports whether the rules stand for a robots.txt the host
// answered with 429 (the host is closed for a short while, not failed).
func (r Rules) RateLimited() bool { return r.rateLimited }

// Unreachable reports whether the rules stand for an unreadable robots.txt.
func (r Rules) Unreachable() bool { return r.unreachable }

// Allowed reports whether path (path plus query, as from PathOf) may be
// fetched. The longest matching pattern wins; Allow wins a tie.
func (r Rules) Allowed(path string) bool {
	if r.denyAll {
		return false
	}
	if path == "" {
		path = "/"
	}
	bestLen := -1
	bestAllow := true
	for _, p := range r.disallow {
		if matched, n := match(p, path); matched && n > bestLen {
			bestLen = n
			bestAllow = false
		}
	}
	for _, p := range r.allow {
		if matched, n := match(p, path); matched && n >= bestLen {
			bestLen = n
			bestAllow = true
		}
	}
	return bestAllow
}

// match reports whether pattern matches path and the pattern's length.
// '*' matches any run of characters and a trailing '$' anchors the end;
// otherwise a pattern is a prefix. An empty pattern matches nothing.
func match(pattern, path string) (bool, int) {
	if pattern == "" {
		return false, 0
	}
	anchored := strings.HasSuffix(pattern, "$")
	body := strings.TrimSuffix(pattern, "$")
	if !globMatch(body, path, anchored) {
		return false, 0
	}
	return true, len(pattern)
}

// globMatch reports whether path starts with (or, when anchored, equals) a
// pattern whose only metacharacter is '*'.
func globMatch(pattern, path string, anchored bool) bool {
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(path, parts[0]) {
		return false
	}
	rest := path[len(parts[0]):]
	if len(parts) == 1 {
		return !anchored || rest == ""
	}
	for i, part := range parts[1:] {
		last := i == len(parts)-2
		if last && anchored {
			return strings.HasSuffix(rest, part)
		}
		idx := strings.Index(rest, part)
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(part):]
	}
	return true
}

// ProductToken is the User-Agent's product name, lowercased: the part
// before the first "/" or space ("opportunities-bot" for
// "opportunities-bot/2.0 (+https://stawicv.com)").
func ProductToken(userAgent string) string {
	t := strings.TrimSpace(userAgent)
	if i := strings.IndexAny(t, "/ "); i >= 0 {
		t = t[:i]
	}
	return strings.ToLower(t)
}

// PathOf is the part of a URL robots rules are matched against: the path
// plus the query string, as a crawler requests it.
func PathOf(u *url.URL) string {
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

// Parse returns the rules of body that apply to userAgent. The groups
// naming userAgent's product token apply; with none, the '*' groups. Every group naming the chosen token is
// merged (RFC 9309 section 2.2.1). An empty User-agent value names no
// agent.
func Parse(body, userAgent string) Rules {
	type group struct {
		agents []string
		rules  Rules
	}
	var (
		groups  []group
		current *group
	)
	if len(body) > MaxBodyBytes {
		body = body[:MaxBodyBytes]
	}
	scanner := bufio.NewScanner(strings.NewReader(body))
	// A line may be as long as the parsed body, so no line is cut or
	// stops the scan (the body is already capped at MaxBodyBytes).
	scanner.Buffer(make([]byte, 0, 64*1024), MaxBodyBytes+1)
	for scanner.Scan() {
		line := scanner.Text()
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		colon := strings.Index(line, ":")
		if line == "" || colon < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		val := strings.TrimSpace(line[colon+1:])
		switch key {
		case "user-agent":
			if current == nil || len(current.rules.disallow) > 0 || len(current.rules.allow) > 0 || current.rules.crawlDelay > 0 {
				groups = append(groups, group{})
				current = &groups[len(groups)-1]
			}
			current.agents = append(current.agents, strings.ToLower(val))
		case "disallow":
			if current != nil {
				current.rules.disallow = append(current.rules.disallow, val)
			}
		case "allow":
			if current != nil {
				current.rules.allow = append(current.rules.allow, val)
			}
		case "crawl-delay":
			if current != nil {
				current.rules.crawlDelay = max(current.rules.crawlDelay, parseCrawlDelay(val))
			}
		}
	}

	// Groups are matched against the crawler's product token (RFC 9309
	// section 2.2.1), not any substring of the full User-Agent: a group
	// named after a word that happens to appear in the UA's comment or URL
	// must not apply.
	token := ProductToken(userAgent)
	chosen := ""
	for i := range groups {
		for _, a := range groups[i].agents {
			if a != "" && a != "*" && a == token {
				chosen = a
			}
		}
	}
	if chosen == "" {
		chosen = "*"
	}
	var merged Rules
	for i := range groups {
		for _, a := range groups[i].agents {
			if a == chosen {
				merged.disallow = append(merged.disallow, groups[i].rules.disallow...)
				merged.allow = append(merged.allow, groups[i].rules.allow...)
				merged.crawlDelay = max(merged.crawlDelay, groups[i].rules.crawlDelay)
				break
			}
		}
	}
	return merged
}
