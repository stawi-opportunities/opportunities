package httpmw

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	corsAllowMethods  = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
	corsAllowHeaders  = "Content-Type, Authorization, Connect-Protocol-Version, Connect-Timeout-Ms, X-Profile-ID, X-Tenant-ID, X-Partition-ID, Idempotency-Key, X-Workspace-Id"
	corsExposeHeaders = "Connect-Content-Encoding, Connect-Accept-Encoding"
)

// OriginAllowList holds allowed CORS origins. Entries are exact origins
// ("https://opportunities.example.org") or a wildcard subdomain
// ("https://*.example.org", matching any subdomain but not the apex).
type OriginAllowList []string

// ParseOrigins parses a comma-separated CORS_ALLOWED_ORIGINS value. Each
// entry must be an origin (scheme http or https, host, optional port; no
// path, query or user info) or https://*.<domain> where domain has at least
// one dot (so a wildcard can never cover a whole public suffix like *.org).
// An invalid entry is an error so the app fails at startup.
func ParseOrigins(raw string) (OriginAllowList, error) {
	var out OriginAllowList
	for _, p := range strings.Split(raw, ",") {
		p = strings.ToLower(strings.TrimRight(strings.TrimSpace(p), "/"))
		if p == "" {
			continue
		}
		if err := validateOriginEntry(p); err != nil {
			return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS entry %q: %w", p, err)
		}
		out = append(out, p)
	}
	return out, nil
}

var hostLabelRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func validateOriginEntry(entry string) error {
	if rest, ok := strings.CutPrefix(entry, "https://*."); ok {
		labels := strings.Split(rest, ".")
		if len(labels) < 2 {
			return errors.New("wildcard must be https://*.<domain> with at least one dot in the domain")
		}
		for _, l := range labels {
			if !hostLabelRE.MatchString(l) {
				return fmt.Errorf("invalid domain label %q in wildcard", l)
			}
		}
		return nil
	}
	if strings.Contains(entry, "*") {
		return errors.New("wildcards are only allowed as https://*.<domain>")
	}
	u, err := url.Parse(entry)
	if err != nil {
		return errors.New("not a valid origin")
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("scheme must be http or https")
	case u.Hostname() == "":
		return errors.New("host is required")
	case u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "":
		return errors.New("an origin has no user info, path, query or fragment")
	}
	if port := u.Port(); port != "" {
		if _, perr := strconv.Atoi(port); perr != nil {
			return errors.New("invalid port")
		}
	}
	return nil
}

// Allows reports whether origin is in the list.
func (l OriginAllowList) Allows(origin string) bool {
	origin = strings.ToLower(strings.TrimSpace(origin))
	if origin == "" || origin == "null" {
		return false
	}
	for _, entry := range l {
		if entry == origin {
			return true
		}
		scheme, host, ok := strings.Cut(entry, "://*.")
		if !ok {
			continue
		}
		prefix := scheme + "://"
		if !strings.HasPrefix(origin, prefix) {
			continue
		}
		rest := strings.TrimPrefix(origin, prefix)
		if strings.HasSuffix(rest, "."+host) && len(rest) > len(host)+1 && !strings.ContainsAny(rest, "/@") {
			return true
		}
	}
	return false
}

// CORS answers browser cross-origin requests for origins in allowed only.
//
//   - An allowed origin gets Access-Control-Allow-Origin (the exact origin)
//     with credentials; a preflight from it gets 204 with the allowed
//     methods and headers.
//   - A preflight (OPTIONS with Origin and Access-Control-Request-Method)
//     from any other origin gets 403 without CORS headers. With an empty
//     list every preflight gets 403, so an edge proxy must answer
//     preflights when it owns CORS.
//   - Any other request from a disallowed origin is served without CORS
//     headers, so the browser withholds the response.
//
// Vary: Origin is always set. Reflecting every Origin with credentials (the
// old behaviour) let any website call the API with the user's credentials.
func CORS(allowed OriginAllowList, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		ok := allowed.Allows(origin)
		if ok {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Expose-Headers", corsExposeHeaders)
		}
		if r.Method == http.MethodOptions && origin != "" && r.Header.Get("Access-Control-Request-Method") != "" {
			if !ok {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
			w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
