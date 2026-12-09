// Package robots reads a site's robots.txt for its Crawl-delay: the
// crawler honours it as a politeness hint (a minimum spacing between
// requests to the host). robots.txt does not decide what is crawled (owner's
// decision, 2026-12-09): Allow and Disallow lines are read only to find
// where each User-agent group ends.
//
// The parser is written here rather than taken from a library: the grammar
// needed (groups, the crawler's product token, merged groups, a 500 KiB cap)
// is short and pinned by this package's tests.
package robots

import (
	"bufio"
	"math"
	"strconv"
	"strings"
	"time"
)

// MaxBodyBytes is how much of a robots.txt is parsed (RFC 9309 asks
// crawlers to parse at least 500 KiB).
const MaxBodyBytes = 512 * 1024

// Rules are what a robots.txt asks of one crawler. The zero value asks
// nothing.
type Rules struct {
	// rateLimited marks rules synthesised because robots.txt answered 429.
	rateLimited bool
	// crawlDelay is the group's Crawl-delay (capped at MaxCrawlDelay).
	crawlDelay time.Duration
}

// MaxCrawlDelay is the longest wait between two requests to a host the
// crawler supports: the run lease keeps this much slack over a slice (a
// page may wait this long), and a recipe's delay_ms may not exceed it. A
// site asking for a longer Crawl-delay is not seeded (the cap would crawl
// it faster than it asks).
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

// AllowAll is the rule set for a site without robots.txt (no hints).
func AllowAll() Rules { return Rules{} }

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

// Parse returns the rules of body that apply to userAgent. The groups
// naming userAgent's product token apply; with none, the '*' groups. Every group naming the chosen token is
// merged (RFC 9309 section 2.2.1). An empty User-agent value names no
// agent.
func Parse(body, userAgent string) Rules {
	type group struct {
		agents []string
		rules  Rules
		// directives: the group has a rule line, so a User-agent line
		// after it starts a new group.
		directives bool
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
			if current == nil || current.directives {
				groups = append(groups, group{})
				current = &groups[len(groups)-1]
			}
			current.agents = append(current.agents, strings.ToLower(val))
		case "disallow", "allow":
			if current != nil {
				current.directives = true
			}
		case "crawl-delay":
			if current != nil {
				current.directives = true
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
				merged.crawlDelay = max(merged.crawlDelay, groups[i].rules.crawlDelay)
				break
			}
		}
	}
	return merged
}
