package httpx

import (
	"fmt"
	"net/url"
	"strings"
)

// robotsExempt reports whether a URL is exempt from the robots.txt gate.
//
// There are two exemptions. One is by URL and the configured ReliefWeb
// appname and is this method. The other is the USAJOBS Search API, and only
// for a request that carries the configured USAJOBS key
// (Client.usajobsAuthorized, credentials.go).
//
// This one is ReliefWeb's official jobs API, by the owner's explicit
// decision ("Allow ReliefWeb's API by exception"). It is ReliefWeb's
// documented, registered interface for programmatic access: every request
// identifies with the appname ReliefWeb approved for us, which the crawler
// holds in its configuration (RELIEFWEB_APPNAME, WithReliefWebAppName) and
// sets on every request to the endpoint, and the crawler keeps its honest
// User-Agent and pacing. Its robots.txt targets crawlers of the site, not
// registered API clients.
//
// The exemption is as narrow as the stock recipes need: host
// api.reliefweb.int, the /v2/jobs list path, and only requests carrying the
// configured appname. ReliefWeb's HTML site (reliefweb.int), any other API
// path and every other host stay under robots.txt.
func (c *Client) robotsExempt(rawURL string) bool {
	u, ok := exemptEndpoint(rawURL)
	return ok && c.reliefWebAppName != "" && u.Query().Get("appname") == c.reliefWebAppName
}

// WithReliefWebAppName configures the appname ReliefWeb approved for the
// crawler. ReliefWeb's API answers no request without an approved appname
// (HTTP 400 without one, 403 for one not approved), so the client sets it
// on every request to the jobs endpoint, replacing whatever appname the
// recipe or source URL carries; with none configured such a request is
// never sent (ErrCredentialMissing, reported as authorization_pending). The
// appname identifies the application rather than authenticating it, but it
// is configuration, never part of a recipe. Configure before the client is
// shared. Returns the receiver for chaining.
func (c *Client) WithReliefWebAppName(appname string) *Client {
	c.reliefWebAppName = strings.TrimSpace(appname)
	return c
}

// withReliefWebAppName returns rawURL with the configured appname when it
// is the ReliefWeb jobs endpoint, and every other URL unchanged.
func (c *Client) withReliefWebAppName(rawURL string) (string, error) {
	u, ok := exemptEndpoint(rawURL)
	if !ok {
		return rawURL, nil
	}
	if c.reliefWebAppName == "" {
		return "", fmt.Errorf("%s: %w: reliefweb appname", rawURL, ErrCredentialMissing)
	}
	q := u.Query()
	if q.Get("appname") == c.reliefWebAppName && len(q["appname"]) == 1 {
		return rawURL, nil
	}
	q.Set("appname", c.reliefWebAppName)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// RobotsExemptEndpoint reports whether rawURL is the endpoint of the robots
// exemption, whatever its query: a source's base URL names the endpoint and
// the client adds the configured appname when it fetches. Source and recipe
// verification use it, so they do not report a URL the crawler may fetch as
// disallowed.
//
// The USAJOBS Search API counts too: the crawler reads it only with the
// configured key (usajobsAuthorized), which verification does not hold.
func RobotsExemptEndpoint(rawURL string) bool {
	_, ok := exemptEndpoint(rawURL)
	return ok || usajobsSearchEndpoint(rawURL)
}

func exemptEndpoint(rawURL string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, false
	}
	return u, strings.EqualFold(u.Hostname(), reliefWebAPIHost) &&
		strings.EqualFold(u.Scheme, "https") &&
		u.User == nil && strings.TrimSuffix(u.EscapedPath(), "/") == reliefWebJobsPath
}

const (
	reliefWebAPIHost  = "api.reliefweb.int"
	reliefWebJobsPath = "/v2/jobs"
)

// exemptURL reports whether rawURL is one a robots.txt exemption can cover
// (ReliefWeb's jobs API, or the USAJOBS Search API): a redirect from such a
// URL to any other is refused, so an exemption never carries a request (or
// the credential it holds) past robots.txt.
func exemptURL(rawURL string) bool {
	_, ok := exemptEndpoint(rawURL)
	return ok || usajobsSearchEndpoint(rawURL)
}
