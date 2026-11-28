// Package contactdetail classifies CV contact details (email or phone)
// before they are stored as platform contacts. CV text is full of numbers
// that look like phones to a loose pattern: year ranges ("2021-2026"),
// dates, IDs. Only details that pass these checks are synced.
package contactdetail

import (
	"regexp"
	"strings"
)

const (
	// minPhoneDigits is the shortest national number we accept.
	minPhoneDigits = 7
	// maxPhoneDigits is the E.164 maximum.
	maxPhoneDigits = 15
)

var (
	emailRE = regexp.MustCompile(`(?i)^[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}$`)
	// phoneCharsRE is the whole-string phone shape: an optional leading +,
	// then digits with space, dash, dot and parenthesis separators.
	phoneCharsRE = regexp.MustCompile(`^\+?[\d\s().\-]+$`)
	digitGroupRE = regexp.MustCompile(`\d+`)
	// extensionRE matches a trailing extension: "ext 12", "ext. 12",
	// "x204", ";ext=204", "#204".
	extensionRE = regexp.MustCompile(`(?i)\s*(?:;\s*ext=|ext\.?|extension|x|#)\s*\d{1,6}\s*$`)
	// dateRE matches yyyy-mm(-dd) and dd/mm/yyyy style dates.
	dateRE = regexp.MustCompile(`^(\d{4}[./\-]\d{1,2}([./\-]\d{1,2})?|\d{1,2}[./\-]\d{1,2}[./\-]\d{2,4})$`)
)

// IsEmail reports whether s is a syntactically plausible email address.
func IsEmail(s string) bool {
	return emailRE.MatchString(strings.TrimSpace(s))
}

// IsPhone reports whether s is a plausible phone number: phone characters
// only, 7 to 15 digits, and not a year, date or date range. A trailing
// extension ("ext 12", "x204") is allowed.
func IsPhone(s string) bool {
	_, ok := Phone(s)
	return ok
}

// Phone returns s without any trailing extension, and whether it is a
// plausible phone number (see IsPhone). Store the returned number: contact
// services validate MSISDNs and reject extension suffixes.
func Phone(s string) (string, bool) {
	s = strings.TrimSpace(extensionRE.ReplaceAllString(strings.TrimSpace(s), ""))
	// Normalise typographic dashes so "2021–2026" is seen as a range.
	norm := strings.NewReplacer("–", "-", "—", "-", "‒", "-").Replace(s)
	if norm == "" || !phoneCharsRE.MatchString(norm) {
		return "", false
	}
	groups := digitGroupRE.FindAllString(norm, -1)
	digits := 0
	for _, g := range groups {
		digits += len(g)
	}
	if digits < minPhoneDigits || digits > maxPhoneDigits {
		return "", false
	}
	if dateRE.MatchString(strings.ReplaceAll(norm, " ", "")) || timelineGroups(groups) {
		return "", false
	}
	return s, true
}

// timelineGroups is true when the digit groups read as a CV timeline rather
// than a phone number: at least two 19xx/20xx years and nothing else but
// one- or two-digit groups (months, days, a duration). It catches year
// ranges ("2021-2026"), month-year ranges ("2019-01 - 2021-03",
// "05.2018 - 06.2020") and "1999 - 2003 (4)".
func timelineGroups(groups []string) bool {
	years := 0
	for _, g := range groups {
		switch {
		case len(g) == 4 && (strings.HasPrefix(g, "19") || strings.HasPrefix(g, "20")):
			years++
		case len(g) <= 2:
		default:
			return false
		}
	}
	return years >= 2
}
