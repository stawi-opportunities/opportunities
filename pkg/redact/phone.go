package redact

import (
	"regexp"
	"strings"

	"github.com/nyaruka/phonenumbers"
	"golang.org/x/text/currency"
)

// Telephone numbers written without "+" or a trunk 0 look like any other
// digits. They are recognised by what the numbering plans allow, in every
// country, and by how numbers and amounts are written.
var (
	// dashRe: a hyphen or dash inside a run, which joins ranges (salary
	// 250000-300000, years 2019-2021) as often as phone groups.
	dashRe = regexp.MustCompile(`[\-\x{2010}-\x{2015}]`)
	// yearGroupsRe: a run made only of years (2018 2019 2020).
	yearGroupsRe = regexp.MustCompile(`^(?:(?:19|20)\d\d\D*)+$`)
	// phoneKeywordRe: a word announcing a number just before it ("call",
	// "tel", "WhatsApp", Swahili "piga simu", French "appel", Portuguese
	// "ligue", Spanish "llamar", Filipino "tawag").
	phoneKeywordRe = regexp.MustCompile(`(?i)(?:^|[^\pL])(?:call|tel|phone|mob|cell?|whats\s?app|zap|sms|text|fax|contact|piga|simu|appel|ring|dial|reach|ligue|llam|rufen|tawag)[^\d]{0,12}$`)
	digitRe        = regexp.MustCompile(`\d`)

	// dateEdgeRe: a run that opens or closes with a date (2026-12-31 09).
	dateEdgeRe = regexp.MustCompile(`^(?:(?:19|20)\d\d[\-./ ](?:0?[1-9]|1[0-2])[\-./ ](?:0?[1-9]|[12]\d|3[01])|(?:0?[1-9]|[12]\d|3[01])[\-./ ](?:0?[1-9]|1[0-2])[\-./ ](?:19|20)\d\d)(?:\D|$)` +
		`|(?:^|\D)(?:(?:19|20)\d\d[\-./ ](?:0[1-9]|1[0-2])[\-./ ](?:0[1-9]|[12]\d|3[01])|(?:0[1-9]|[12]\d|3[01])[\-./ ](?:0[1-9]|1[0-2])[\-./ ](?:19|20)\d\d)$`)
	// datesRe: a run made only of full dates (01.02.2026 - 28.02.2026).
	datesRe = regexp.MustCompile(`^(?:(?:(?:19|20)\d\d[\-./ ]\d{1,2}[\-./ ]\d{1,2}|\d{1,2}[\-./ ]\d{1,2}[\-./ ](?:19|20)\d\d)(?:\D+|$))+$`)
	// identifierRe: a word just before the run that makes it a reference
	// or an id ("Ref: 4478...", "Job ID 1415...", "Requisition no.").
	identifierRe = regexp.MustCompile(`(?i)(?:^|[^\pL])(?:(?:ref|reference|req|requisition|id|isbn|ean|sku|iban|vat|tin|invoice|tender|serial)(?:[\s:.\-]*(?:id|ref|no|nr|number|code))?|(?:job|jobs|vacancy|position|posting|post|advert|opportunity|project|application)[\s\-]*(?:id|ref|reference|no|nr|number|code))[\s:.#\-]*$|#\s*$`)
	// thousandsRe: an amount in groups of three (1 500 000, 47.500).
	thousandsRe = regexp.MustCompile(`^\d{1,3}(?:[\s.\x{a0}\x{2009}\x{202f}]\d{3})+$`)
	// moneyBeforeRe: a currency sign or a three-letter word at the end.
	moneyBeforeRe = regexp.MustCompile(`(?:[$€£¥₦₹₱₵₩₫]|(?:^|[^\pL])(Rs|Ksh|Ush|Tsh|[A-Z]{3})\.?)\s*$`)

	// areaCodeRe: a national number with its area code in parentheses:
	// (415) 555-2671, (11) 91234-5678.
	areaCodeRe = regexp.MustCompile(`^\(\d{2,4}\)\D{0,3}\d{2,5}\D?\d{3,5}$`)
	// northAmericaRe: 415-555-2671, 415.555.2671, 415 555 2671.
	northAmericaRe = regexp.MustCompile(`^[2-9]\d\d[\s.\-\x{a0}\x{2010}-\x{2015}][2-9]\d\d[\s.\-\x{a0}\x{2010}-\x{2015}]\d{4}$`)
	// brazilMobileRe: 11 91234-5678.
	brazilMobileRe = regexp.MustCompile(`^[1-9]\d[\s.\x{a0}]9\d{4}[\s.\-\x{2010}-\x{2015}]\d{4}$`)
)

// Lengths of a number with its country calling code. A shorter one is taken
// only when it is written in groups: ten digits in one piece are as often a
// job or record id.
const (
	minCompactDigits = 11
	minGroupedDigits = 9
	maxPhoneDigits   = 15
)

// validPhone reports whether the candidate run is a telephone number; before
// is the text just ahead of it.
func validPhone(run, before string) bool {
	run = strings.TrimSpace(runTagRe.ReplaceAllString(strings.ReplaceAll(run, "&nbsp;", " "), " "))
	digits := digitsOf(run)
	n := len(digits)
	lead := strings.TrimLeft(run, "(")
	switch {
	case strings.HasPrefix(lead, "+"):
		return n >= 8
	case datesRe.MatchString(run):
		return false
	case strings.HasPrefix(digits, "00"):
		return n >= 10
	case strings.HasPrefix(digits, "0"):
		// National numbers with a trunk 0 are 9 to 11 digits; a longer
		// run is two numbers written one after the other.
		return n >= 9
	}
	// No "+" or trunk 0: a run of years, or two long digit groups joined by
	// a dash (a salary range), is never a number.
	if yearGroupsRe.MatchString(lead) || rangeLike(run) {
		return false
	}
	if n >= 9 && n <= maxPhoneDigits && phoneKeywordRe.MatchString(before) {
		return true
	}
	if n < minGroupedDigits || identifierRe.MatchString(before) || afterCurrency(before) || dateEdgeRe.MatchString(run) {
		return false
	}
	return nationalFormat(run) || anyInternational(run)
}

// nationalFormat reports a number written the way only telephone numbers
// are, without a country code.
func nationalFormat(run string) bool {
	switch {
	case areaCodeRe.MatchString(run):
		n := len(digitsOf(run))
		return n >= 9 && n <= 11
	case northAmericaRe.MatchString(run):
		return diallable("1" + digitsOf(run))
	default:
		return brazilMobileRe.MatchString(run)
	}
}

// anyInternational reports whether the run is a number that opens with its
// country calling code, or holds one next to other digits: "447911123456
// 919876543210", "44 7911 123456 2026".
func anyInternational(run string) bool {
	if international(run) {
		return true
	}
	fields := strings.Fields(run)
	if len(fields) < 2 {
		return false
	}
	for _, f := range fields {
		if len(digitsOf(f)) >= minCompactDigits && international(f) {
			return true
		}
	}
	prefix := fields[0]
	for _, f := range fields[1:] {
		if len(digitsOf(prefix)) >= minCompactDigits && international(prefix) {
			return true
		}
		if prefix += " " + f; len(digitsOf(prefix)) > maxPhoneDigits {
			break
		}
	}
	return false
}

// international reports whether the whole run is a number a telephone can
// reach, written with its country calling code and no "+".
func international(run string) bool {
	digits := digitsOf(run)
	if len(digits) > maxPhoneDigits || amountLike(run) {
		return false
	}
	if len(digits) < minCompactDigits {
		first := strings.IndexFunc(run, func(r rune) bool { return r < '0' || r > '9' })
		if len(digits) < minGroupedDigits || first < 1 || first > 3 ||
			phonenumbers.GetRegionCodeForCountryCode(atoi(run[:first])) == phonenumbers.UNKNOWN_REGION {
			return false
		}
	}
	return diallable(digits)
}

// diallable reports whether digits, led by a country calling code, are a
// number some numbering plan has in use. The trunk 0 many write after the
// code (44 (0)20 ..., 254 0722 ...) and the 1 Mexico used to put there for
// mobiles are allowed.
func diallable(digits string) bool {
	if validNumber(digits) {
		return true
	}
	if rest, ok := strings.CutPrefix(digits, "521"); ok && validNumber("52"+rest) {
		return true
	}
	for cc := 1; cc <= 3 && cc < len(digits); cc++ {
		if digits[cc] == '0' && phonenumbers.GetRegionCodeForCountryCode(atoi(digits[:cc])) != phonenumbers.UNKNOWN_REGION &&
			validNumber(digits[:cc]+digits[cc+1:]) {
			return true
		}
	}
	return false
}

func validNumber(digits string) bool {
	num, err := phonenumbers.Parse("+"+digits, "")
	return err == nil && phonenumbers.IsValidNumber(num)
}

// amountLike reports an amount, or a range of two, rather than a number:
// round thousands (1 500 000 000) or thousands on both sides of one dash
// (47 500 - 52 000).
func amountLike(run string) bool {
	run = strings.TrimSpace(run)
	if thousandsRe.MatchString(run) && strings.HasSuffix(run, "000") {
		return true
	}
	parts := dashRe.Split(run, -1)
	if len(parts) != 2 {
		return false
	}
	from, to := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	return thousandsRe.MatchString(from) && thousandsRe.MatchString(to)
}

// afterCurrency reports whether before ends with a currency sign or code.
func afterCurrency(before string) bool {
	m := moneyBeforeRe.FindStringSubmatch(before)
	if m == nil {
		return false
	}
	if len(m[1]) != 3 || m[1] == "Ksh" || m[1] == "Ush" || m[1] == "Tsh" {
		return true
	}
	_, err := currency.ParseISO(m[1])
	return err == nil
}

// rangeLike reports whether a dash joins two groups of 5+ digits, as in a
// salary range, rather than the short groups of a phone number.
func rangeLike(run string) bool {
	parts := dashRe.Split(run, -1)
	for i := 1; i < len(parts); i++ {
		a, b := len(digitsOf(parts[i-1])), len(digitsOf(parts[i]))
		// 91-98765-43210 has a third group: only 6+ digits are a range there.
		if least := min(a, b); least >= 6 || least == 5 && len(parts) == 2 {
			return true
		}
	}
	return false
}

func digitsOf(s string) string { return strings.Join(digitRe.FindAllString(s, -1), "") }

// atoi reads a short run of digits.
func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}
