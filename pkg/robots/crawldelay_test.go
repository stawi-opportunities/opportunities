package robots

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Crawl-delay is read from the group that applies to the crawler (seconds,
// fractions allowed), capped at MaxCrawlDelay; unreadable values and other
// agents' delays are ignored.
func TestCrawlDelay(t *testing.T) {
	const ua = "opportunities-bot/2.0 (+https://stawicv.com)"
	cases := []struct {
		name, body string
		want       time.Duration
	}{
		{"none", "User-agent: *\nDisallow: /private\n", 0},
		{"star group", "User-agent: *\nCrawl-delay: 10\n", 10 * time.Second},
		{"fraction", "User-agent: *\nCrawl-delay: 1.5\n", 1500 * time.Millisecond},
		{"two minutes honoured", "User-agent: *\nCrawl-delay: 120\n", 2 * time.Minute},
		{"capped", "User-agent: *\nCrawl-delay: 600\n", MaxCrawlDelay},
		{"unreadable", "User-agent: *\nCrawl-delay: soon\n", 0},
		{"negative", "User-agent: *\nCrawl-delay: -3\n", 0},
		{"own group wins", "User-agent: *\nCrawl-delay: 30\n\nUser-agent: opportunities-bot\nCrawl-delay: 2\nDisallow: /x\n", 2 * time.Second},
		{"other agent only", "User-agent: googlebot\nCrawl-delay: 9\n\nUser-agent: *\nDisallow:\n", 0},
		{"delay-only group then another agent", "User-agent: googlebot\nCrawl-delay: 9\nUser-agent: *\nCrawl-delay: 4\n", 4 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Parse(tc.body, ua).CrawlDelay())
		})
	}
}
