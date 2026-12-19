// Package phonenumber reads phone numbers of any country, over the
// libphonenumber metadata.
package phonenumber

import (
	"regexp"
	"strings"

	"github.com/nyaruka/phonenumbers"
)

// Normalize returns raw as E.164 ("+254712345678"). phoneCountry (ISO-3166
// alpha-2) is the country the person said the phone is from, "" when they did
// not: never where they are or where they want to work, which would turn the
// number into a stranger's. Without it only a number that says its country
// ("+254 …", "00254 …") is read: bare digits can be a local number somewhere
// and an international one elsewhere. With it, bare digits are a mobile of
// that country, else an international number without its plus, else any other
// number of the country. ok is false for anything else: the number is then
// not known.
func Normalize(raw, phoneCountry string) (string, bool) {
	s := strings.TrimSpace(raw)
	digits, ok := digitsOf(s)
	if !ok {
		return "", false
	}
	if strings.HasPrefix(strings.TrimLeft(s, " ("), "+") { // also "(+254) 712 345678"
		return international(digits)
	}
	if rest, found := strings.CutPrefix(digits, "00"); found {
		return international(rest)
	}
	if strings.TrimSpace(phoneCountry) == "" {
		return "", false
	}
	n := readLocal(digits, phoneCountry)
	// Brackets hold an area code: such a number is never international.
	if (n == nil || !isMobile(n)) && digits[0] != '0' && !strings.Contains(s, "(") {
		if abroad := parseInternational(digits); abroad != nil && phonenumbers.IsValidNumber(abroad) {
			n = abroad
		}
	}
	if n == nil {
		return "", false
	}
	return phonenumbers.Format(n, phonenumbers.E164), true
}

// isMobile reports whether a number may be a mobile; North America does not
// tell its mobiles from its landlines.
func isMobile(n *phonenumbers.PhoneNumber) bool {
	t := phonenumbers.GetNumberType(n)
	return t == phonenumbers.MOBILE || t == phonenumbers.FIXED_LINE_OR_MOBILE
}

// digitsOf is a phone number's digits; ok is false when s holds anything else
// than a number and the separators people write in it, or too few digits.
func digitsOf(s string) (string, bool) {
	var b strings.Builder
	plus := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && b.Len() == 0 && !plus:
			plus = true
		case strings.ContainsRune(" -().", r):
		default:
			return "", false
		}
	}
	return b.String(), b.Len() >= 5
}

// readLocal reads digits the way they are dialled inside country; nil when
// they are not a number there.
func readLocal(digits, country string) *phonenumbers.PhoneNumber {
	country = strings.ToUpper(strings.TrimSpace(country))
	n, err := phonenumbers.Parse(digits, country)
	if err != nil || !phonenumbers.IsValidNumberForRegion(n, country) {
		return nil
	}
	return n
}

// international reads digits that follow a "+" or "00".
func international(digits string) (string, bool) {
	if n := parseInternational(digits); n != nil && phonenumbers.IsPossibleNumber(n) {
		return phonenumbers.Format(n, phonenumbers.E164), true
	}
	return Plain(digits)
}

// Plain is digits as an international number without checking its range, for
// numbers the metadata does not know: a new range, or an older way of writing
// one ("5215512345678", a Mexican mobile with the former 1).
func Plain(raw string) (string, bool) {
	digits, ok := digitsOf(strings.TrimSpace(raw))
	if !ok || len(digits) < 8 || len(digits) > 15 || digits[0] == '0' {
		return "", false
	}
	return "+" + digits, true
}

func parseInternational(digits string) *phonenumbers.PhoneNumber {
	n, err := phonenumbers.Parse("+"+digits, "")
	if err != nil {
		return nil
	}
	return n
}

// IsValid reports whether an E.164 number is in a range in use.
func IsValid(e164 string) bool {
	n, err := phonenumbers.Parse(e164, "")
	return err == nil && phonenumbers.IsValidNumber(n)
}

// Country is the country (ISO-3166 alpha-2) of an E.164 number; "" when it
// belongs to none (a satellite or toll-free range) or cannot be read.
func Country(e164 string) string {
	n, err := phonenumbers.Parse(e164, "")
	if err != nil {
		return ""
	}
	region := phonenumbers.GetRegionCodeForNumber(n)
	if region == "" {
		region = phonenumbers.GetRegionCodeForCountryCode(int(n.GetCountryCode()))
	}
	if len(region) != 2 || region == "ZZ" {
		return ""
	}
	return region
}

var (
	// amountRangeRe is a pay range with grouped thousands: "12.000 - 15.000",
	// "850.000 - 950.000", "12 500 - 15 750".
	amountRangeRe = regexp.MustCompile(`^\d{1,3}(?:[.\s]\d{3})+\s*[-–]\s*\d{1,3}(?:[.\s]\d{3})+$`)
	// amountRe is one figure with grouped thousands: "12.500.000".
	amountRe = regexp.MustCompile(`^\d{1,3}(?:\.\d{3})+$`)
	yearRe   = regexp.MustCompile(`^(?:19|20)\d\d$`)
	groupsRe = regexp.MustCompile(`\d+`)
)

// LooksLocal reports whether run, digits with separators between them found
// in text, is a phone number of country rather than figures side by side
// (pay, dates, hours): "(11) 91234-5678" in BR is, "65000-80000" in IN is
// not.
func LooksLocal(run, country string) bool {
	// A comma never stands inside a phone number: it groups thousands or
	// separates two numbers.
	for part := range strings.SplitSeq(run, ",") {
		if localNumber(strings.TrimSpace(part), country) {
			return true
		}
	}
	return false
}

func localNumber(run, country string) bool {
	if country == "" || amountRangeRe.MatchString(run) || amountRe.MatchString(run) {
		return false
	}
	groups := groupsRe.FindAllString(run, -1)
	figures := true // every group is a round figure of four digits or more: "65000-80000", "35500 42250"
	for _, g := range groups {
		if yearRe.MatchString(g) && len(groups) > 1 && len(groups) < 4 {
			return false // a date or a span of years
		}
		figures = figures && len(g) >= 4 && strings.HasSuffix(g, "0")
	}
	digits := strings.Join(groups, "")
	return !figures && len(digits) >= 8 && readLocal(digits, country) != nil
}
