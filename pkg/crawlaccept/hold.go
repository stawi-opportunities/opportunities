package crawlaccept

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Hold reasons: why an accepted listing is kept off the site until a
// moderator looks at it. Informal job boards carry scams that charge the
// seeker ("registration fee", "send Ksh 500 to apply"), recruit into
// pyramid schemes, or are nothing but a phone number.
const (
	HoldFee       = "fee"
	HoldMLM       = "mlm"
	HoldPhoneOnly = "phone_only"
)

var (
	// feeRe: the seeker is asked to pay to get the job (English, Swahili).
	feeRe = regexp.MustCompile(`(?i)\b(?:(?:registration|application|processing|interview|training|uniform|placement|booking|commitment|clearance)\s+fees?` +
		`|pay\s+(?:\S+\s+){0,4}(?:to|before)\s+(?:apply|applying|register|registration|secure|be\s+(?:shortlisted|considered|employed|hired))` +
		`|(?:send|tuma)\s+(?:\S+\s+){0,3}(?:ksh|kes|kshs|sh|shs|shilingi|money|pesa|mpesa|m-pesa)\b` +
		`|lipa\s+(?:ada|ksh|kes|kshs|sh|shs|shilingi|\d)` +
		`|ada\s+ya\s+(?:usajili|maombi|fomu))`)
	// mlmRe: network marketing and pyramid recruitment.
	mlmRe = regexp.MustCompile(`(?i)\b(?:mlm|network\s+marketing|multi-?level\s+marketing|pyramid\s+scheme|be\s+your\s+own\s+boss` +
		`|recruit\s+(?:others|people|friends)\s+and\s+earn|earn\s+(?:\w+\s+){0,3}(?:daily|weekly)\s+from\s+home|unlimited\s+income|passive\s+income)\b`)
	// phoneRunRe: a phone number in an ad (local or international).
	phoneRunRe = regexp.MustCompile(`\+?\d[\d\s-]{7,}\d`)
	// contactWords are what is left of an ad that is only a number to call.
	contactWords = map[string]bool{
		"call": true, "phone": true, "tel": true, "whatsapp": true, "sms": true, "text": true, "contact": true,
		"piga": true, "simu": true, "now": true, "us": true, "on": true, "or": true, "and": true, "for": true,
		"details": true, "info": true, "more": true, "urgently": true, "urgent": true, "haraka": true, "sasa": true,
		"tuma": true, "ujumbe": true, "kwa": true, "au": true, "na": true,
	}
)

// HoldReason returns why a job listing should be held from publishing, or
// "" when it may go live. It holds, never rejects: a moderator can release
// a false positive (unhide), and the listing is not lost.
func HoldReason(title, description string) string {
	text := domain.DecodeEntities(title + "\n" + stripTags(description))
	switch {
	case asksFee(text):
		return HoldFee
	case mlmRe.MatchString(text):
		return HoldMLM
	case onlyPhone(stripTags(description)):
		return HoldPhoneOnly
	}
	return ""
}

// jobHoldReason is HoldReason for jobs only: a tender's document fee or a
// scholarship's application fee is no scam.
func jobHoldReason(kind, title, description string) string {
	if kind != "job" {
		return ""
	}
	return HoldReason(title, description)
}

// negationRe ends a text that denies a fee: "we do not charge any",
// "no", "hakuna", "bila", "free of".
var negationRe = regexp.MustCompile(`(?i)\b(?:no|not|never|don'?t|doesn'?t|without|free\s+of|hakuna|bila|hatutozi|hatuchukui)\b[^.!?\n]{0,30}$`)

// asksFee reports whether text asks the seeker to pay, ignoring warnings
// that deny it ("We do not charge any registration fee").
func asksFee(text string) bool {
	for _, m := range feeRe.FindAllStringIndex(text, -1) {
		if !negationRe.MatchString(text[max(0, m[0]-40):m[0]]) {
			return true
		}
	}
	return false
}

// onlyPhone reports whether a description says nothing but a phone number
// to call: no word about the work beside the contact words.
func onlyPhone(description string) bool {
	if !phoneRunRe.MatchString(description) {
		return false
	}
	rest := phoneRunRe.ReplaceAllString(description, " ")
	for _, w := range strings.FieldsFunc(strings.ToLower(rest), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if !contactWords[w] {
			return false
		}
	}
	return true
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

func stripTags(s string) string { return tagRe.ReplaceAllString(s, " ") }
