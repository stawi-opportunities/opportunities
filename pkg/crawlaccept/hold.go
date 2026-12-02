package crawlaccept

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Hold reasons: why an accepted listing is kept off the site until a
// moderator looks at it. Informal job boards carry scams that charge the
// seeker ("registration fee of Ksh 500", "send Ksh 300 to apply"), recruit
// into pyramid schemes, or are nothing but a phone number.
const (
	HoldFee       = "fee"
	HoldMLM       = "mlm"
	HoldPhoneOnly = "phone_only"
)

// amount is a currency or a figure right where a payment is asked for.
const amount = `(?:ksh\.?|kes|kshs\.?|shs?\.?|tshs?|tzs|ushs?|ugx|usd|us\$|\$|shilingi|sh\.|\d)`

var (
	// feeRes: the seeker is told to pay. A fee a job handles ("compute
	// loan processing fees", "collect school fees") or that an employer
	// pays ("we pay your training fees") is no hold; only a payment
	// addressed to the applicant, or one with its amount, is.
	feeRes = []*regexp.Regexp{
		// "you / applicants / candidates … pay / send / deposit / lipa"
		regexp.MustCompile(`(?i)\b(?:you|applicants?|candidates?|job\s*seekers?|interested\s+(?:persons?|candidates?|applicants?)|wewe|waombaji|mwombaji)\b[^.!?\n]{0,40}?\b(?:pay|send|deposit|lipa|tuma|kulipa)\b`),
		// "pay / send / deposit Ksh 500", "lipa 500", "tuma sh. 300"
		regexp.MustCompile(`(?i)\b(?:pay|send|deposit|lipa|tuma)\s+(?:a\s+(?:fee\s+of\s+)?)?` + amount),
		// "registration fee of Ksh 500", "processing fee: 1,000"
		regexp.MustCompile(`(?i)\b(?:registration|application|processing|interview|training|uniform|placement|booking|commitment|clearance|medical)\s+fees?\s*(?:of|is|:|-)?\s*` + amount),
		// "lipa ada" (pay the fee), "ada ya usajili ni Ksh 500"
		regexp.MustCompile(`(?i)\blipa\s+ada\b|\bada\s+ya\s+(?:usajili|maombi|fomu)\s+(?:ni\s+)?` + amount),
	}
	// warningRe marks a paragraph that warns about fees rather than asks
	// for one: "we don't ask candidates to pay any money", "never pay",
	// "registration fee scams are common", "Hakuna ada".
	warningRe = regexp.MustCompile(`(?i)\b(?:scams?|fraud\w*|fake|beware|never\s+pay|free\s+of\s+charge|(?:do(?:es)?\s*n[o']?t|don'?t|will\s+not|won'?t|never|no|not)\s+(?:[^.!?\s]+\s+){0,4}?(?:ask|charge|require|request|collect|demand|pay|fees?|money)|hakuna\s+(?:ada|malipo)|bila\s+malipo|hatutozi|hatuchukui)\b`)
	// mlmRe: network marketing and pyramid recruitment.
	mlmRe = regexp.MustCompile(`(?i)\b(?:mlm|network\s+marketing|multi-?level\s+marketing|pyramid\s+scheme|be\s+your\s+own\s+boss` +
		`|recruit\s+(?:others|people|friends)\s+and\s+earn|earn\s+(?:\w+\s+){0,3}(?:daily|weekly)\s+from\s+home|unlimited\s+income)\b`)
	// phoneRunRe: a phone number in an ad (local or international).
	phoneRunRe = regexp.MustCompile(`\+?\d[\d\s-]{7,}\d`)
	// contactWords are what is left of an ad that is only a number to call.
	contactWords = map[string]bool{
		"call": true, "phone": true, "tel": true, "whatsapp": true, "sms": true, "text": true, "contact": true,
		"piga": true, "simu": true, "now": true, "us": true, "on": true, "or": true, "and": true, "for": true,
		"details": true, "info": true, "more": true, "urgently": true, "urgent": true, "haraka": true, "sasa": true,
		"tuma": true, "ujumbe": true, "kwa": true, "au": true, "na": true,
	}
	// paragraphBreakRe ends a paragraph in a listing's HTML or text.
	paragraphBreakRe = regexp.MustCompile(`(?i)</(?:p|li|div|h\d)>|<br\s*/?>|\n\s*\n`)
	tagRe            = regexp.MustCompile(`<[^>]*>`)
)

// HoldReason returns why a job ad should be held from publishing, or ""
// when it may go live. It holds, never rejects: a moderator can release a
// false positive (unhide), and the listing is not lost.
func HoldReason(title, description string) string {
	paras := paragraphs(title + "\n\n" + description)
	for _, p := range paras {
		if asksFee(p) {
			return HoldFee
		}
	}
	for _, p := range paras {
		if mlmRe.MatchString(p) {
			return HoldMLM
		}
	}
	if onlyPhone(stripTags(description)) {
		return HoldPhoneOnly
	}
	return ""
}

// holdReasonFor is HoldReason where scams are: job ads that name no
// employer, or any job ad from a board of informal classifieds
// (Source.Informal). A named company's ad that handles "processing fees"
// is a credit officer's job, not a scam.
func holdReasonFor(kind string, src *domain.Source, company, title, description string) string {
	if kind != "job" {
		return "" // a tender's document fee or a scholarship's application fee
	}
	if !src.Informal && !domain.PlaceholderEmployer(domain.EmployerKey(company)) {
		return ""
	}
	return HoldReason(title, description)
}

// asksFee reports whether a paragraph asks the seeker to pay. A paragraph
// that warns about fees ("we never ask candidates to pay") asks nothing.
func asksFee(paragraph string) bool {
	if warningRe.MatchString(paragraph) {
		return false
	}
	for _, re := range feeRes {
		if re.MatchString(paragraph) {
			return true
		}
	}
	return false
}

// paragraphs splits a listing into its paragraphs as plain text.
func paragraphs(s string) []string {
	s = paragraphBreakRe.ReplaceAllString(s, "\n\n")
	var out []string
	for _, p := range strings.Split(s, "\n\n") {
		if p = strings.TrimSpace(domain.DecodeEntities(stripTags(p))); p != "" {
			out = append(out, p)
		}
	}
	return out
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

func stripTags(s string) string { return tagRe.ReplaceAllString(s, " ") }
