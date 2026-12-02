package sourceverify

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// RobotsHTTPChecker fetches /robots.txt over HTTP and answers Allowed with
// the same rules and status policy as the crawler's robots cache
// (pkg/robots): 2xx is parsed, any other 4xx allows everything, and 5xx,
// 429 or a network error is robots.ErrUnreachable, so a source is not
// approved while its robots.txt cannot be read. The client owns the
// timeout.
type RobotsHTTPChecker struct {
	client HTTPDoer
}

// NewRobotsHTTPChecker returns a checker that fetches robots.txt with
// client (whose own timeout bounds the fetch).
func NewRobotsHTTPChecker(client HTTPDoer) *RobotsHTTPChecker {
	return &RobotsHTTPChecker{client: client}
}

// Allowed implements RobotsChecker.
func (r *RobotsHTTPChecker) Allowed(ctx context.Context, rawURL, userAgent string) (bool, error) {
	if r.client == nil {
		return true, nil
	}
	// The crawler's one robots.txt exemption (ReliefWeb's official API,
	// fetched with the registered appname): verification must not report
	// it as disallowed.
	if httpx.RobotsExemptEndpoint(rawURL) {
		return true, nil
	}
	target, err := url.Parse(rawURL)
	if err != nil || target.Host == "" {
		return false, fmt.Errorf("invalid url: %q", rawURL)
	}
	robotsURL := target.Scheme + "://" + target.Host + "/robots.txt"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, robotsURL, nil)
	if err != nil {
		return false, fmt.Errorf("robots request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := r.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("%s: %w: %w", robotsURL, robots.ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return false, fmt.Errorf("%s: %w (status %d)", robotsURL, robots.ErrUnreachable, resp.StatusCode)
	case resp.StatusCode >= 400:
		return true, nil
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return false, fmt.Errorf("%s: %w (status %d)", robotsURL, robots.ErrUnreachable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, robots.MaxBodyBytes))
	if err != nil {
		return false, fmt.Errorf("%s: %w: %w", robotsURL, robots.ErrUnreachable, err)
	}
	return robots.Parse(string(body), userAgent).Allowed(robots.PathOf(target)), nil
}
