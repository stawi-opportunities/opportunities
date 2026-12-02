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
		return parseDateMDY(s, time.UTC)
	}
	transformRegistry["parse_date_mdy_eat"] = func(s string, _ transformCtx) (string, error) {
		return parseDateMDY(s, eat)
	}
	transformRegistry["refuse_internal_advert"] = func(s string, _ transformCtx) (string, error) {
		return refuseInternalAdvert(s)
	}
	transformRegistry["base64_decode"] = func(s string, _ transformCtx) (string, error) {
		return base64Decode(s)
	}
}

var (
	// "WASH Officer-Wajir at Save the Children International December
	// 2026": the board's byline, the employer and the month it was posted,
	// after the role.
	// A bare trailing "<Month> <Year>" is left alone: it can be the role's
	// own ("Graduate Trainee Programme January 2027").
	titleAtEmployerDated = regexp.MustCompile(`(?i)^(.+?)\s+at\s+\S.*\s(?:january|february|march|april|may|june|july|august|september|october|november|december)\s+\d{4}$`)
	// "Learning Manager (Internal Advert)", "Internal Vacancy: …".
	internalAdvertRe = regexp.MustCompile(`(?i)\binternal\s+(?:advert(?:isement)?|vacancy|applicants\s+only)\b`)
)

// eat is East Africa Time (UTC+3, no daylight saving), fixed so the
// crawler needs no time-zone database.
var eat = time.FixedZone("EAT", 3*60*60)

// stripTitleByline drops the byline a board appends to its job titles,
// " at <employer> <Month> <Year>". Any other title is returned as it was
// (trimmed).
func stripTitleByline(title string) string {
	title = strings.TrimSpace(wsRe.ReplaceAllString(title, " "))
	if m := titleAtEmployerDated.FindStringSubmatch(title); m != nil {
		if role := strings.Trim(m[1], " ,-–—|:"); role != "" {
			return role
		}
	}
	return title
}

// refuseInternalAdvert fails on a title marked as an internal advert, so a
// required title drops the posting: only staff may apply.
func refuseInternalAdvert(title string) (string, error) {
	if internalAdvertRe.MatchString(title) {
		return "", fmt.Errorf("refuse_internal_advert: internal advert %q", title)
	}
	return title, nil
}

// mdyLayouts are month-first dates, as US-built portals print them
// ("12/06/26 12:00:00 PM", "11/16/26"), two- or four-digit years.
var mdyLayouts = []string{
	"01/02/06 3:04:05 PM", "01/02/06:3:04:05 PM", "01/02/06", "01/02/2006 3:04:05 PM", "01/02/2006",
}

// parseDateMDY reads a month-first date (parse_date reads "01/02/2006" day
// first) as a local time in loc; out is RFC 3339 in UTC, as parse_date
// gives.
func parseDateMDY(s string, loc *time.Location) (string, error) {
	s = strings.TrimSpace(wsRe.ReplaceAllString(s, " "))
	s = strings.Replace(s, ": ", ":", 1) // "12/12/26: 5:00:00 PM"
	for _, layout := range mdyLayouts {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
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
