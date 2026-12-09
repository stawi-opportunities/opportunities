package httpx

import (
	"fmt"
	"net/url"
	"strings"
)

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
	u, ok := reliefWebEndpoint(rawURL)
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

func reliefWebEndpoint(rawURL string) (*url.URL, bool) {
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

// apiEndpointURL reports whether rawURL is one of the registered APIs the
// client sends our credentials to (ReliefWeb's jobs API with the approved
// appname, the USAJOBS Search API with its key): a redirect from such a URL
// to any other is refused, so neither credential leaves its endpoint.
func apiEndpointURL(rawURL string) bool {
	_, ok := reliefWebEndpoint(rawURL)
	return ok || usajobsSearchEndpoint(rawURL)
}
