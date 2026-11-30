package robots

import (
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
		{"own token is case-insensitive", "User-agent: *\nDisallow: /\n\nUser-agent: Opportunities-Bot\nAllow: /\n", "/jobs", true},
		{"a word in the UA comment is not the token", "User-agent: *\nAllow: /\n\nUser-agent: stawicv\nDisallow: /\n", "/jobs", true},
		{"a token prefix is not the token", "User-agent: *\nAllow: /\n\nUser-agent: opportunities\nDisallow: /\n", "/jobs", true},
		{"a line longer than 64 KiB", "User-agent: *\nDisallow: /" + strings.Repeat("x", 70*1024) + "\nDisallow: /private\n", "/private/1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse(tc.robots, ua).Allowed(tc.path); got != tc.want {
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

func TestProductToken(t *testing.T) {
	for ua, want := range map[string]string{
		"opportunities-bot/2.0 (+https://stawicv.com)": "opportunities-bot",
		"Mozilla/5.0 (compatible)":                     "mozilla",
		"plainbot":                                     "plainbot",
	} {
		if got := ProductToken(ua); got != want {
			t.Errorf("ProductToken(%q) = %q, want %q", ua, got, want)
		}
	}
}
