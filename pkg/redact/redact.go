// Package redact strips credentials from connection strings (queue URLs,
// cache DSNs, database DSNs, proxy URLs) before they are logged or returned
// in errors.
package redact

import (
	"net/url"
	"regexp"
	"strings"
)

// Placeholder replaces every credential.
const Placeholder = "REDACTED"

// secretParam matches query or keyword parameter names that carry secrets.
var secretParam = regexp.MustCompile(`(?i)(pass|pwd|secret|token|key|seed|credential|auth|jwt|signature)`)

// keywordPassword matches password=... in a libpq keyword/value DSN.
var keywordPassword = regexp.MustCompile(`(?i)\b(password|passwd)\s*=\s*('[^']*'|\S+)`)

// userinfo matches scheme://userinfo@ for strings url.Parse rejects.
var userinfo = regexp.MustCompile(`(://)[^/?#\s]*@`)

// URL returns raw with credentials removed: the whole userinfo (both NATS
// tokens and redis passwords can sit in either half), secret-looking query
// parameter values, and password= in keyword DSNs. Strings that do not
// parse are scrubbed by pattern rather than returned unchanged.
func URL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		return keywordPassword.ReplaceAllString(raw, "${1}="+Placeholder)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return userinfo.ReplaceAllString(raw, "${1}"+Placeholder+"@")
	}
	if u.User != nil {
		u.User = url.User(Placeholder)
	}
	if u.RawQuery != "" {
		q := u.Query()
		changed := false
		for k := range q {
			if secretParam.MatchString(k) {
				q.Set(k, Placeholder)
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	return u.String()
}
