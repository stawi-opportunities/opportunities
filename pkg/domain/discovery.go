package domain

import (
	"net/url"
	"strings"
)

// SafeHTTPURL returns raw as an absolute http(s) URL with the scheme and host
// lowercased, or "" for anything else (javascript:, data:, protocol-relative,
// relative, unparseable). Discovery reads URLs off third-party pages and the
// admin UI renders them as links, so only these are ever stored.
func SafeHTTPURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.Opaque != "" || u.User != nil {
		return ""
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	return u.String()
}

// Sanitize keeps only the http(s) URLs of the evidence (SafeHTTPURL): an
// unsafe terms URL is cleared, unsafe sample URLs are dropped.
func (e *DiscoveryEvidence) Sanitize() {
	if e == nil {
		return
	}
	e.TermsURL = SafeHTTPURL(e.TermsURL)
	kept := e.SampleURLs[:0]
	for _, u := range e.SampleURLs {
		if s := SafeHTTPURL(u); s != "" {
			kept = append(kept, s)
		}
	}
	if len(kept) == 0 {
		kept = nil
	}
	e.SampleURLs = kept
}
