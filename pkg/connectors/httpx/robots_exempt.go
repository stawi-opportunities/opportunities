package httpx

import (
	"net/url"
	"strings"
)

// robotsExempt reports whether a URL is exempt from the robots.txt gate.
//
// There are two exemptions. One is by URL alone and is this function. The
// other is the USAJOBS Search API, and only for a request that carries the
// configured USAJOBS key (Client.usajobsAuthorized, credentials.go).
//
// This one is ReliefWeb's official jobs API, by the
// owner's explicit decision ("Allow ReliefWeb's API by exception"). It is
// ReliefWeb's documented, registered interface for programmatic access:
// requests identify with an appname ReliefWeb approved for us ("stawicv"),
// and the crawler keeps its honest User-Agent and pacing. Its robots.txt
// targets crawlers of the site, not registered API clients.
//
// The exemption is as narrow as the stock recipe needs: host
// api.reliefweb.int, the /v2/jobs list path, and only requests carrying
// appname=stawicv. ReliefWeb's HTML site (reliefweb.int), any other API
// path and every other host stay under robots.txt.
func robotsExempt(rawURL string) bool {
	u, ok := exemptEndpoint(rawURL)
	return ok && u.Query().Get("appname") == reliefWebAppName
}

// RobotsExemptEndpoint reports whether rawURL is the endpoint of the robots
// exemption, whatever its query: a source's base URL names the endpoint and
// the recipe adds the registered appname when it fetches. Source and recipe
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
	reliefWebAppName  = "stawicv"
)

// exemptURL reports whether rawURL is one a robots.txt exemption can cover
// (ReliefWeb's jobs API with its appname, or the USAJOBS Search API): a
// redirect from such a URL to any other is refused, so an exemption never
// carries a request (or the credential it holds) past robots.txt.
func exemptURL(rawURL string) bool {
	return robotsExempt(rawURL) || usajobsSearchEndpoint(rawURL)
}
