package sourceverify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/robots"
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
	c := NewRobotsHTTPChecker(robotsDoer{body: brighterMondayRobots})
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

type statusDoer struct{ status int }

func (d statusDoer) Do(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: d.status, Body: io.NopCloser(strings.NewReader(""))}, nil
}

// The verifier agrees with the crawler's robots cache: 5xx and 429 are
// "unreachable" (not approved), other 4xx allow everything.
func TestRobotsHTTPCheckerStatusPolicy(t *testing.T) {
	for status, want := range map[int]string{503: "unreachable", 429: "unreachable", 404: "allow", 401: "allow"} {
		ok, err := NewRobotsHTTPChecker(statusDoer{status}).Allowed(context.Background(), "https://example.org/jobs", "bot")
		switch want {
		case "unreachable":
			if !errors.Is(err, robots.ErrUnreachable) || ok {
				t.Errorf("%d: ok=%v err=%v, want ErrUnreachable", status, ok, err)
			}
		default:
			if err != nil || !ok {
				t.Errorf("%d: ok=%v err=%v, want allowed", status, ok, err)
			}
		}
	}
}

// Verification knows the crawler's one robots.txt exemption (ReliefWeb's
// official jobs API): a ReliefWeb source is not reported as disallowed,
// while ReliefWeb's site and other API paths still follow robots.txt.
func TestRobotsHTTPCheckerKnowsTheExemption(t *testing.T) {
	c := NewRobotsHTTPChecker(robotsDoer{body: "User-agent: *\nDisallow: /\n"})
	ctx := context.Background()
	for url, want := range map[string]bool{
		"https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=KEN": true,
		"https://api.reliefweb.int/v2/jobs?appname=stawicv":                              true,
		"https://api.reliefweb.int/v2/reports":                                           false,
		"https://reliefweb.int/jobs":                                                     false,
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
