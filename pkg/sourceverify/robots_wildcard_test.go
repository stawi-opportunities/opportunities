package sourceverify

import (
	"testing"
	"time"
)

func TestParseRobots_WildcardsAnchorsAndCrawlDelay(t *testing.T) {
	body := `User-agent: *
Disallow: /*/lp/
Disallow: /*.pdf$
Disallow: /search?*q=
Crawl-delay: 2

User-agent: opportunities-bot
Disallow: /private
Crawl-delay: 5
`
	star := ParseRobots(body, "other-bot/1.0")
	cases := []struct {
		path string
		want bool
	}{
		{"/companies/acme/lp/landing", false},
		{"/companies/acme/jobs/1", true},
		{"/files/spec.pdf", false},
		{"/files/spec.pdf?x=1", true},
		{"/search?page=2&q=go", false},
		{"/search", true},
	}
	for _, tc := range cases {
		if got := star.Allowed(tc.path); got != tc.want {
			t.Errorf("Allowed(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
	if star.CrawlDelay() != 2*time.Second {
		t.Errorf("* crawl delay = %s, want 2s", star.CrawlDelay())
	}
	ours := ParseRobots(body, "opportunities-bot/2.0 (+https://stawicv.com)")
	if ours.Allowed("/private/x") || !ours.Allowed("/companies/acme/lp/x") {
		t.Errorf("the specific group must replace the * group")
	}
	if ours.CrawlDelay() != 5*time.Second {
		t.Errorf("our crawl delay = %s, want 5s", ours.CrawlDelay())
	}
}

func TestParseRobots_CrawlDelayIsCapped(t *testing.T) {
	r := ParseRobots("User-agent: *\nCrawl-delay: 3600\n", "bot")
	if r.CrawlDelay() != time.Minute {
		t.Errorf("crawl delay = %s, want the 1m cap", r.CrawlDelay())
	}
}
