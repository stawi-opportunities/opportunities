// Package redact strips credentials from connection strings (queue URLs,
// cache DSNs, database DSNs, proxy URLs, signed URLs) before they are
// logged or returned in errors.
//
// It works on the text, not on a parsed URL: url.Parse splits the
// authority at the first '/', '?' or '#', so a password holding one of
// those either fails to parse or parses with part of the password left in
// the path. Redaction therefore errs towards masking too much.
package redact

import (
	"regexp"
	"sort"
	"strings"
)

// Placeholder replaces every credential.
const Placeholder = "REDACTED"

var (
	// schemePrefix matches a leading "scheme://" (after optional spaces).
	schemePrefix = regexp.MustCompile(`^\s*[A-Za-z][A-Za-z0-9+.\-]*://`)
	// keywordSecret matches password=... (and similar) in a libpq-style
	// keyword/value DSN; a quoted value may contain spaces.
	keywordSecret = regexp.MustCompile(`(?i)\b([a-z_]*(?:password|passwd|secret|token))\s*=\s*('[^']*'|\S+)`)
	// queryParam matches one query or matrix parameter. The value runs to
	// the next '&' or space, past a stray '#', so a secret is never cut short.
	queryParam = regexp.MustCompile(`([?&;])([^=&#\s]+)=([^&\s]*)`)
	// secretParam matches parameter names that carry secrets, including
	// Azure SAS "sig".
	secretParam = regexp.MustCompile(`(?i)(pass|pwd|secret|token|key|seed|credential|auth|jwt|signature|^sig$)`)
)

// URL returns raw with credentials removed:
//   - userinfo: everything from the first "://" (or the start, for
//     "user:pass@host") to the last '@', which in a comma-separated server
//     list covers every server's credentials;
//   - values of secret-looking query parameters;
//   - password=/secret=/token= values in keyword DSNs.
//
// Every range is found on the original text and overlapping ranges are
// merged, so one rule cannot hide a secret from another (a '@' inside a
// signature, a "?sig=" inside a password).
func URL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var spans [][2]int
	if strings.Contains(raw, "@") {
		spans = append(spans, userinfoSpans(raw)...)
	}
	for _, m := range keywordSecret.FindAllStringSubmatchIndex(raw, -1) {
		spans = append(spans, [2]int{m[4], m[5]})
	}
	for _, m := range queryParam.FindAllStringSubmatchIndex(raw, -1) {
		if secretParam.MatchString(raw[m[4]:m[5]]) && m[7] > m[6] {
			spans = append(spans, [2]int{m[6], m[7]})
		}
	}
	return mask(raw, spans)
}

// mask replaces each merged span of s with Placeholder.
func mask(s string, spans [][2]int) string {
	if len(spans) == 0 {
		return s
	}
	return maskWith(s, spans, Placeholder)
}

// mergeSpans sorts the spans and merges the ones that overlap or touch.
func mergeSpans(spans [][2]int) [][2]int {
	if len(spans) == 0 {
		return nil
	}
	sorted := append([][2]int(nil), spans...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i][0] < sorted[j][0] })
	out := [][2]int{sorted[0]}
	for _, sp := range sorted[1:] {
		cur := &out[len(out)-1]
		if sp[0] <= cur[1] {
			cur[1] = max(cur[1], sp[1])
			continue
		}
		out = append(out, sp)
	}
	return out
}

// userinfoSpans returns the userinfo span of s: from where the first
// server's userinfo would start (after a leading "scheme://", else the
// start) to the last '@'. For a comma-separated server list this masks the
// hosts between the first and the last credential too: a ",scheme://" that
// seems to separate servers may itself be part of a password, so per-server
// masking could leave password fragments behind.
func userinfoSpans(s string) [][2]int {
	from := 0
	if m := schemePrefix.FindStringIndex(s); m != nil {
		from = m[1]
	}
	at := strings.LastIndex(s, "@")
	if at <= from {
		return nil
	}
	return [][2]int{{from, at}}
}
