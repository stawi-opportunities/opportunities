package sourceverify

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Excerpts of robots.txt files served by boards the crawler reads.
const (
	brighterMondayRobots = `User-agent: *
Disallow: /job/
Disallow: /*q=*
Disallow: /*page=*
Allow: *page=2$
Allow: *page=2&
`
	reliefWebRobots = `User-agent: *
Disallow: /search/
Disallow: /*&page=*
Disallow: /*/rss.xml
`
	myJobMagRobots = `User-agent: *
Disallow: /search/jobs?*
Disallow: /*?
Disallow: /apply-now/
`
	careers24Robots = `User-agent: Scrapy
User-agent: SemrushBot
Disallow: /
`
)

func TestRobotsRules(t *testing.T) {
	const ua = "opportunities-bot/2.0 (+https://stawicv.com)"
	cases := []struct {
		name   string
		robots string
		path   string
		want   bool
	}{
		{"wildcard query param disallowed", brighterMondayRobots, "/jobs?page=12", false},
		{"anchored allow beats wildcard disallow", brighterMondayRobots, "/jobs?page=2", true},
		{"anchored allow needs the end", brighterMondayRobots, "/jobs?page=23", false},
		{"allow with trailing ampersand", brighterMondayRobots, "/jobs?page=2&sort=new", true},
		{"listing detail allowed", brighterMondayRobots, "/listings/accountant-0k2e8m", true},
		{"prefix disallow still works", brighterMondayRobots, "/job/123", false},
		{"rss under any section disallowed", reliefWebRobots, "/jobs/rss.xml", false},
		{"second query param page disallowed", reliefWebRobots, "/jobs?advanced-search=%28C131%29&page=1", false},
		{"country listing allowed", reliefWebRobots, "/jobs?advanced-search=%28C131%29", true},
		{"job page allowed", reliefWebRobots, "/job/4240425/photographer", true},
		{"any query disallowed", myJobMagRobots, "/jobs?page=2", false},
		{"sitemap allowed", myJobMagRobots, "/sitemap-sub-jobs.xml", true},
		{"job page allowed without query", myJobMagRobots, "/job/accountant-i-km-4", true},
		{"group for other agents does not apply", careers24Robots, "/jobs/adverts/123", true},
		{"star groups are merged", "User-agent: *\nDisallow: /a\n\nUser-agent: other\nDisallow: /\n\nUser-agent: *\nDisallow: /b\n", "/b/1", false},
		{"first star group still applies after merge", "User-agent: *\nDisallow: /a\n\nUser-agent: *\nDisallow: /b\n", "/a/1", false},
		{"empty agent names no agent", "User-agent:\nDisallow: /\n\nUser-agent: *\nDisallow: /private\n", "/jobs", true},
		{"own token beats star", "User-agent: *\nDisallow: /\n\nUser-agent: opportunities-bot\nAllow: /\n", "/jobs", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseRobots(tc.robots, ua).allowed(tc.path); got != tc.want {
				t.Errorf("allowed(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, path  string
		anchored, want bool
	}{
		{"/a", "/abc", false, true},
		{"/a", "/abc", true, false},
		{"/a*c", "/abc", true, true},
		{"/a*c", "/abcd", true, false},
		{"/*.xml", "/x/y.xml", true, true},
		{"/*q=*", "/jobs?q=nurse", false, true},
		{"/*q=*", "/jobs", false, false},
		{"*page=2", "/jobs?page=2", true, true},
	}
	for _, tc := range cases {
		if got := globMatch(tc.pattern, tc.path, tc.anchored); got != tc.want {
			t.Errorf("globMatch(%q, %q, %v) = %v, want %v", tc.pattern, tc.path, tc.anchored, got, tc.want)
		}
	}
}

type robotsDoer struct{ body string }

func (d robotsDoer) Do(req *http.Request) (*http.Response, error) {
	if req.URL.Path != "/robots.txt" {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(d.body))}, nil
}

// The checker must match the query string: a prefix check on the path
// alone allowed "?page=12" on a board that forbids it.
func TestRobotsHTTPCheckerMatchesQuery(t *testing.T) {
	c := NewRobotsHTTPChecker(robotsDoer{body: brighterMondayRobots}, 0)
	ctx := context.Background()
	for url, want := range map[string]bool{
		"https://www.brightermonday.co.ke/jobs?page=12":               false,
		"https://www.brightermonday.co.ke/jobs?page=2":                true,
		"https://www.brightermonday.co.ke/listings/accountant-0k2e8m": true,
	} {
		got, err := c.Allowed(ctx, url, "opportunities-bot/2.0")
		if err != nil {
			t.Fatalf("Allowed(%q): %v", url, err)
		}
		if got != want {
			t.Errorf("Allowed(%q) = %v, want %v", url, got, want)
		}
	}
}
