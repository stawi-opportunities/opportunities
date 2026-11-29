package sourceverify

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/robots"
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, robots.MaxBodyBytes))
	if err != nil {
		return true, nil
	}
	return robots.Parse(string(body), userAgent).Allowed(robots.PathOf(target)), nil
}
