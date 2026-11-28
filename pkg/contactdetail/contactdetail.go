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
	// dateRE matches yyyy-mm(-dd) and dd/mm/yyyy style dates.
	dateRE = regexp.MustCompile(`^(\d{4}[./\-]\d{1,2}([./\-]\d{1,2})?|\d{1,2}[./\-]\d{1,2}[./\-]\d{2,4})$`)
)

// IsEmail reports whether s is a syntactically plausible email address.
func IsEmail(s string) bool {
	return emailRE.MatchString(strings.TrimSpace(s))
}

// IsPhone reports whether s is a plausible phone number: phone characters
// only, 7 to 15 digits, and not a year, year range or date.
func IsPhone(s string) bool {
	s = strings.TrimSpace(s)
	// Normalise typographic dashes so "2021–2026" is seen as a range.
	s = strings.NewReplacer("–", "-", "—", "-", "‒", "-").Replace(s)
	if s == "" || !phoneCharsRE.MatchString(s) {
		return false
	}
	groups := digitGroupRE.FindAllString(s, -1)
	digits := 0
	for _, g := range groups {
		digits += len(g)
	}
	if digits < minPhoneDigits || digits > maxPhoneDigits {
		return false
	}
	if dateRE.MatchString(strings.ReplaceAll(s, " ", "")) {
		return false
	}
	return !allYears(groups)
}

// allYears is true when every digit group is a four-digit 19xx/20xx year
// ("2021-2026", "2014 2018 2019"): a CV timeline, not a phone number.
func allYears(groups []string) bool {
	if len(groups) < 2 {
		return false
	}
	for _, g := range groups {
		if len(g) != 4 || (!strings.HasPrefix(g, "19") && !strings.HasPrefix(g, "20")) {
			return false
		}
	}
	return true
}
