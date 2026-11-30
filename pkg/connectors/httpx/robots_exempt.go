package httpx

import (
	"net/url"
	"strings"
)

// robotsExempt reports whether a URL is exempt from the robots.txt gate.
//
// There is exactly one exemption: ReliefWeb's official jobs API, by the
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
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), reliefWebAPIHost) &&
		strings.EqualFold(u.Scheme, "https") &&
		strings.TrimSuffix(u.Path, "/") == reliefWebJobsPath &&
		u.Query().Get("appname") == reliefWebAppName
}

const (
	reliefWebAPIHost  = "api.reliefweb.int"
	reliefWebJobsPath = "/v2/jobs"
	reliefWebAppName  = "stawicv"
)
