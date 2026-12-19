// Package phonenumber reads phone numbers of any country, over the
// libphonenumber metadata.
package phonenumber

import (
	"regexp"
	"strings"

	"github.com/nyaruka/phonenumbers"
)

// Normalize returns raw as E.164 ("+254712345678"). A number written the
// local way ("0712 345 678", "(11) 91234-5678") is read in country (ISO-3166
// alpha-2); without a country only an international number is accepted. ok is
// false when raw is not a phone number.
func Normalize(raw, country string) (string, bool) {
	s := strings.TrimSpace(raw)
	var b strings.Builder
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
		case strings.ContainsRune(" -().", r):
		default:
			return "", false
		}
	}
	digits := b.String()
	international := strings.HasPrefix(s, "+")
	if !international && strings.HasPrefix(digits, "00") {
		international, digits = true, digits[2:]
	}
	if len(digits) < 5 {
		return "", false
	}
	if !international {
		if n, err := phonenumbers.Parse(digits, strings.ToUpper(strings.TrimSpace(country))); err == nil && phonenumbers.IsPossibleNumber(n) {
			return phonenumbers.Format(n, phonenumbers.E164), true
		}
		if digits[0] == '0' {
			return "", false
		}
		// An international number without its plus ("254712345678"), as
		// message senders are often given.
		n, err := phonenumbers.Parse("+"+digits, "")
		if err != nil || !phonenumbers.IsValidNumber(n) {
			return "", false
		}
		return phonenumbers.Format(n, phonenumbers.E164), true
	}
	if n, err := phonenumbers.Parse("+"+digits, ""); err == nil && phonenumbers.IsPossibleNumber(n) {
		return phonenumbers.Format(n, phonenumbers.E164), true
	}
	// A number in full international form is kept even when the metadata does
	// not know its range yet.
	if len(digits) < 8 || len(digits) > 15 || digits[0] == '0' {
		return "", false
	}
	return "+" + digits, true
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
	// amountRangeRe is a pay range with grouped thousands: "12,000 - 15,000",
	// "850.000 - 950.000", "12 500 - 15 750".
	amountRangeRe = regexp.MustCompile(`^\d{1,3}(?:[.,\s]\d{3})+\s*[-–]\s*\d{1,3}(?:[.,\s]\d{3})+$`)
	// amountRe is one figure with grouped thousands: "1,200,000".
	amountRe = regexp.MustCompile(`^\d{1,3}(?:,\d{2,3})+$`)
	yearRe   = regexp.MustCompile(`^(?:19|20)\d\d$`)
	groupsRe = regexp.MustCompile(`\d+`)
)

// LooksLocal reports whether run, digits with separators between them found
// in text, is a phone number of country rather than figures side by side
// (pay, dates, hours): "(11) 91234-5678" in BR is, "65000-80000" in IN is
// not.
func LooksLocal(run, country string) bool {
	run = strings.TrimSpace(run)
	if country == "" || amountRangeRe.MatchString(run) || amountRe.MatchString(run) {
		return false
	}
	groups := groupsRe.FindAllString(run, -1)
	round := 0
	for _, g := range groups {
		if yearRe.MatchString(g) && len(groups) > 1 && len(groups) < 4 {
			return false // a date or a span of years
		}
		if strings.HasSuffix(g, "00") {
			round++
		}
	}
	if round == len(groups) {
		return false // "65000-80000", "100000000"
	}
	digits := strings.Join(groups, "")
	if len(digits) < 8 {
		return false
	}
	n, err := phonenumbers.Parse(digits, strings.ToUpper(country))
	return err == nil && phonenumbers.IsValidNumberForRegion(n, strings.ToUpper(country))
}
