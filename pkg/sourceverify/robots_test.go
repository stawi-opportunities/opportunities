package sourceverify

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

const brighterMondayRobots = `User-agent: *
Disallow: /job/
Disallow: /*page=*
Allow: *page=2$
`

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
