package sourceverify

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RobotsHTTPChecker fetches /robots.txt over HTTP and answers Allowed
// against the User-agent / Disallow / Allow directives, with Google's '*'
// and '$' pattern syntax, matched on path plus query. Crawl-delay,
// Sitemap, and other extensions are ignored.
//
// Designed to be permissive on errors: a missing or malformed robots.txt
// is treated as "allow all" so an operator-friendly source is not
// rejected because of a transient network blip.
type RobotsHTTPChecker struct {
	client  HTTPDoer
	timeout time.Duration
}

// NewRobotsHTTPChecker returns a checker that fetches robots.txt with
// the given client. timeout defaults to 5s.
func NewRobotsHTTPChecker(client HTTPDoer, timeout time.Duration) *RobotsHTTPChecker {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &RobotsHTTPChecker{client: client, timeout: timeout}
}

// Allowed implements RobotsChecker.
func (r *RobotsHTTPChecker) Allowed(ctx context.Context, rawURL, userAgent string) (bool, error) {
	if r.client == nil {
		return true, nil
	}
	target, err := url.Parse(rawURL)
	if err != nil || target.Host == "" {
		return false, fmt.Errorf("invalid url: %q", rawURL)
	}
	robotsURL := target.Scheme + "://" + target.Host + "/robots.txt"

	fetchCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, robotsURL, nil)
	if err != nil {
		return true, nil
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := r.client.Do(req)
	if err != nil {
		// Network error: be permissive.
		return true, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode >= 500 {
		return true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return true, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return true, nil
	}
	rules := parseRobots(string(body), userAgent)
	return rules.allowed(robotsPath(target)), nil
}

// robotRules holds the disallow/allow patterns that apply to a single
// User-agent group. Patterns are stored in their raw form; the longest
// matching pattern wins.
type robotRules struct {
	disallow []string
	allow    []string
}

func (r robotRules) allowed(path string) bool {
	if path == "" {
		path = "/"
	}
	// Longest match wins (Allow vs Disallow). RFC-style robots.txt does
	// not actually mandate this, but it matches Google's published
	// behaviour and is the de-facto standard.
	bestLen := -1
	bestAllow := true
	for _, p := range r.disallow {
		if matched, n := robotsMatch(p, path); matched && n > bestLen {
			bestLen = n
			bestAllow = false
		}
	}
	for _, p := range r.allow {
		if matched, n := robotsMatch(p, path); matched && n >= bestLen {
			bestLen = n
			bestAllow = true
		}
	}
	return bestAllow
}

func robotsMatch(pattern, path string) (bool, int) {
	if pattern == "" {
		// Empty Disallow == allow everything.
		return false, 0
	}
	// Google's grammar: '*' matches any run of characters and a trailing
	// '$' anchors the end of the URL. Without either, a rule is a prefix.
	// Boards lean on both (BrighterMonday "Disallow: /*page=*", ReliefWeb
	// "Disallow: /*/rss.xml"), so a prefix-only matcher allowed URLs the
	// site forbids.
	anchored := strings.HasSuffix(pattern, "$")
	body := strings.TrimSuffix(pattern, "$")
	if !globMatch(body, path, anchored) {
		return false, 0
	}
	return true, len(pattern)
}

// globMatch reports whether path starts with (or, when anchored, equals) a
// robots pattern whose only metacharacter is '*'.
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

// robotsPath is the part of a URL robots rules are matched against: the
// path plus the query string, as crawlers request it.
func robotsPath(u *url.URL) string {
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

// parseRobots returns the robotRules that apply to userAgent. The
// matching algorithm follows Google's: pick the longest User-agent token
// that is a case-insensitive substring of userAgent; fall back to '*' if
// nothing matches.
func parseRobots(body, userAgent string) robotRules {
	type group struct {
		agents []string
		rules  robotRules
	}

	var groups []group
	var current *group

	scanner := bufio.NewScanner(strings.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		colon := strings.Index(line, ":")
		if colon < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		val := strings.TrimSpace(line[colon+1:])

		switch key {
		case "user-agent":
			if current == nil || len(current.rules.disallow) > 0 || len(current.rules.allow) > 0 {
				groups = append(groups, group{})
				current = &groups[len(groups)-1]
			}
			current.agents = append(current.agents, strings.ToLower(val))
		case "disallow":
			if current == nil {
				continue
			}
			current.rules.disallow = append(current.rules.disallow, val)
		case "allow":
			if current == nil {
				continue
			}
			current.rules.allow = append(current.rules.allow, val)
		}
	}

	// The most specific agent token in the UA selects its groups; with none,
	// the '*' groups apply. Every group naming the chosen token is merged
	// (RFC 9309 section 2.2.1). An empty User-agent value names no agent.
	uaLower := strings.ToLower(userAgent)
	chosen := ""
	for i := range groups {
		for _, a := range groups[i].agents {
			if a != "" && a != "*" && strings.Contains(uaLower, a) && len(a) > len(chosen) {
				chosen = a
			}
		}
	}
	if chosen == "" {
		chosen = "*"
	}
	var merged robotRules
	for i := range groups {
		for _, a := range groups[i].agents {
			if a == chosen {
				merged.disallow = append(merged.disallow, groups[i].rules.disallow...)
				merged.allow = append(merged.allow, groups[i].rules.allow...)
				break
			}
		}
	}
	return merged
}
