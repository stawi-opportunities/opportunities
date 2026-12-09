package robots

import (
	"strings"
	"testing"
	"time"
)

// A Disallow line never matters; the group that applies to the crawler is
// still chosen by its product token, so its Crawl-delay is the one read.
func TestParse_ChoosesTheCrawlersGroup(t *testing.T) {
	const ua = "opportunities-bot/2.0 (+https://stawicv.com)"
	cases := []struct {
		name, body string
		want       time.Duration
	}{
		{"disallow everything still parses", "User-agent: *\nDisallow: /\nCrawl-delay: 4\n", 4 * time.Second},
		{"star groups are merged", "User-agent: *\nDisallow: /a\n\nUser-agent: other\nCrawl-delay: 9\n\nUser-agent: *\nCrawl-delay: 3\n", 3 * time.Second},
		{"empty agent names no agent", "User-agent:\nCrawl-delay: 9\n\nUser-agent: *\nCrawl-delay: 2\n", 2 * time.Second},
		{"own token beats star", "User-agent: *\nCrawl-delay: 30\n\nUser-agent: opportunities-bot\nCrawl-delay: 1\n", time.Second},
		{"own token is case-insensitive", "User-agent: *\nCrawl-delay: 30\n\nUser-agent: Opportunities-Bot\nCrawl-delay: 1\n", time.Second},
		{"a word in the UA comment is not the token", "User-agent: *\nCrawl-delay: 1\n\nUser-agent: stawicv\nCrawl-delay: 50\n", time.Second},
		{"a line longer than 64 KiB", "User-agent: *\nDisallow: /" + strings.Repeat("x", 70*1024) + "\nCrawl-delay: 6\n", 6 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse(tc.body, ua).CrawlDelay(); got != tc.want {
				t.Errorf("CrawlDelay() = %v, want %v", got, tc.want)
			}
		})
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
