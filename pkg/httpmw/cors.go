package httpmw

import (
	"net/http"
	"strings"
)

const (
	corsAllowMethods  = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
	corsAllowHeaders  = "Content-Type, Authorization, Connect-Protocol-Version, Connect-Timeout-Ms, X-Profile-ID, X-Tenant-ID, X-Partition-ID, Idempotency-Key"
	corsExposeHeaders = "Connect-Content-Encoding, Connect-Accept-Encoding"
)

// OriginAllowList holds allowed CORS origins. Entries are exact origins
// ("https://opportunities.example.org") or a wildcard subdomain
// ("https://*.example.org", matching any subdomain but not the apex).
type OriginAllowList []string

// ParseOrigins splits a comma-separated CORS_ALLOWED_ORIGINS value.
func ParseOrigins(raw string) OriginAllowList {
	var out OriginAllowList
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimRight(strings.TrimSpace(p), "/"); p != "" {
			out = append(out, strings.ToLower(p))
		}
	}
	return out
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
// Credentialed CORS headers are never sent to an origin outside the list
// (reflecting any Origin with credentials let every site call the API with
// the user's cookies or tokens). A disallowed preflight gets 403; other
// requests pass through without CORS headers, so the browser blocks the
// response. An empty list sets no CORS headers at all (an edge proxy owns
// CORS).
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
