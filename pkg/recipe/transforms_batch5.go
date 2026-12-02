package recipe

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Transforms for sources batch 5 (2026-12-02).
func init() {
	transformRegistry["strip_title_byline"] = func(s string, _ transformCtx) (string, error) {
		return stripTitleByline(s), nil
	}
	transformRegistry["parse_date_mdy"] = func(s string, _ transformCtx) (string, error) {
		return parseDateMDY(s)
	}
	transformRegistry["base64_decode"] = func(s string, _ transformCtx) (string, error) {
		return base64Decode(s)
	}
}

var (
	// "WASH Officer-Wajir at Save the Children International December
	// 2026": the board's byline, the employer and the month it was posted,
	// after the role.
	titleAtEmployerDated = regexp.MustCompile(`(?i)^(.+?)\s+at\s+\S.*\s(?:january|february|march|april|may|june|july|august|september|october|november|december)\s+\d{4}$`)
	// "SafetySA Digital and Content Marketing Manager, Midrand December
	// 2026": only the month byline.
	titleDated = regexp.MustCompile(`(?i)^(.+?)\s+(?:january|february|march|april|may|june|july|august|september|october|november|december)\s+\d{4}$`)
)

// stripTitleByline drops the byline a board appends to its job titles:
// " at <employer> <Month> <Year>", or a bare " <Month> <Year>". A title
// with neither is returned as it was (trimmed).
func stripTitleByline(title string) string {
	title = strings.TrimSpace(wsRe.ReplaceAllString(title, " "))
	for _, re := range []*regexp.Regexp{titleAtEmployerDated, titleDated} {
		if m := re.FindStringSubmatch(title); m != nil {
			if role := strings.Trim(m[1], " ,-–—|:"); role != "" {
				return role
			}
		}
	}
	return title
}

// mdyLayouts are month-first dates, as US-built portals print them
// ("12/06/26 12:00:00 PM", "11/16/26"), two- or four-digit years.
var mdyLayouts = []string{
	"01/02/06 3:04:05 PM", "01/02/06:3:04:05 PM", "01/02/06", "01/02/2006 3:04:05 PM", "01/02/2006",
}

// parseDateMDY reads a month-first date (parse_date reads "01/02/2006" day
// first); out is RFC 3339 in UTC, as parse_date gives.
func parseDateMDY(s string) (string, error) {
	s = strings.TrimSpace(wsRe.ReplaceAllString(s, " "))
	s = strings.Replace(s, ": ", ":", 1) // "12/12/26: 5:00:00 PM"
	for _, layout := range mdyLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339), nil
		}
	}
	return "", fmt.Errorf("parse_date_mdy: unrecognized date %q", s)
}

// base64Decode decodes a standard base64 field (an API that ships a
// posting's HTML body base64-encoded).
func base64Decode(s string) (string, error) {
	s = strings.TrimSpace(s)
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", fmt.Errorf("base64_decode: %w", err)
	}
	return string(b), nil
}
