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
	// applicantPayRe: the applicant is the one who pays or sends
	// ("Applicants will be required to pay a fee"); clause is what follows
	// within the sentence.
	applicantPayRe = regexp.MustCompile(`(?i)\b(?:you|applicants?|candidates?|job\s*seekers?|interested\s+(?:persons?|candidates?|applicants?)|wewe|waombaji|mwombaji)\b([^.!?\n]{0,40}?)\b(?:pay|send|deposit|lipa|tuma|kulipa)\b([^.!?\n]*)`)
	// payAmountRe: a payment verb followed directly by an amount ("pay
	// Ksh 500", "lipa 500", "send 300 to 07…").
	payAmountRe = regexp.MustCompile(`(?i)\b(pay|send|deposit|lipa|tuma)\s+(?:a\s+(?:fee\s+of\s+)?)?(` + amount + `)`)
	// feeAmountRe: a named fee with its amount ("registration fee of Ksh
	// 500", "processing fee: 1,000"). It holds even beside a warning.
	feeAmountRe = regexp.MustCompile(`(?i)\b(?:registration|application|processing|interview|training|uniform|placement|booking|commitment|clearance|medical)\s+fees?\s*(?:of|is|:|-)?\s*` + amount +
		`|\bada\s+ya\s+(?:usajili|maombi|fomu)\s+(?:ni\s+)?` + amount)
	// payTheFeeRe: "lipa ada" (pay the fee).
	payTheFeeRe = regexp.MustCompile(`(?i)\blipa\s+ada\b`)
	// moneyWordRe: the clause is about money, not attention or reports.
	moneyWordRe = regexp.MustCompile(`(?i)\b(?:fees?|money|pesa|m-?pesa|ada|ksh|kes|kshs|shilingi|shs?|usd|charges?|malipo)\b|\$`)
	// statementRe: M-Pesa statements are documents an applicant sends.
	statementRe = regexp.MustCompile(`(?i)\bm-?pesa\s+statements?\b`)
	// employerPaysRe ends the text before "pay" when the employer pays:
	// "We pay", "will pay", "the company pays".
	// "You will pay" is the applicant; "we will pay" the employer.
	employerPaysRe = regexp.MustCompile(`(?i)\b(?:we|employer|company|management|they|i)(?:\s+(?:will|shall|also|do))?\s*$`)
	// willPayRe ends the text before "pay" with "will"/"shall": the
	// employer's promise ("Will pay 12k") unless the applicant is named.
	willPayRe = regexp.MustCompile(`(?i)\b(?:will|shall)\s*$`)
	// applicantLeadRe: the applicant is the subject before "will pay".
	applicantLeadRe = regexp.MustCompile(`(?i)\b(?:you|applicants?|candidates?|job\s*seekers?|wewe|waombaji|mwombaji)\b[^.!?\n]{0,25}$`)
	// wageWordLeadRe: "Daily pay 700", "good pay 15k".
	wageWordLeadRe = regexp.MustCompile(`(?i)\b(?:daily|weekly|monthly|hourly|good|net|gross|basic|starting|attractive)\s*$`)
	// rateTailRe: the amount is a rate the job pays: per delivery, for each
	// sale, a percentage commission.
	rateTailRe = regexp.MustCompile(`(?i)^\s*(?:ksh\.?|kes|kshs\.?|shs?\.?|shilingi|usd|\$)?\s*[\d,.\s/=]*(?:k\b)?\s*(?:%|per\s+\w+|for\s+(?:each|every)\b|each\b|a\s+piece\b|/\s*[a-z]+)`)
	// upfrontRes: other ways ads demand money up front, read per sentence:
	// "Uniform costs 500, payable before starting", "Bring 1000 for
	// uniform", "Kuja na 500 ya fomu", "A refundable deposit of 2,000 is
	// required".
	payableRe        = regexp.MustCompile(`(?i)\bpayable\b`)
	sentenceAmountRe = regexp.MustCompile(`(?i)(?:ksh\.?|kes|kshs\.?|shs?\.?|shilingi|usd|\$)?\s*\d[\d,]{2,}`)
	sentenceWageRe   = regexp.MustCompile(`(?i)\b(?:salary|salaries|mshahara|wages?|per\s+(?:month|day|week|hour)|monthly|weekly|daily|commission|kwa\s+(?:mwezi|siku))\b`)
	bringAmountRe    = regexp.MustCompile(`(?i)\b(?:bring|come\s+with|carry|kuja\s+na|leta|beba)\s+(?:(?:ksh\.?|kes|kshs\.?|shs?\.?|shilingi|usd|\$)\s*\d|\d[\d,]{2,}\b(?:\s*(?:/=|bob|shillings?|shilingi))?\s*(?:for|ya|of|cash|money|pesa)\b)`)
	depositRe        = regexp.MustCompile(`(?i)\brefundable\s+deposit\b|\bdeposit\s+of\s+(?:ksh\.?|kes|kshs\.?|shs?\.?|usd|\$)?\s*\d[^.!?\n]{0,30}\b(?:required|payable|needed|inahitajika)\b`)
	sentenceSplitRe  = regexp.MustCompile(`[.!?\n]+\s*`)
	// wageTailRe: what follows the amount says it is pay for the job.
	wageTailRe = regexp.MustCompile(`(?i)^\s*(?:ksh\.?|kes|kshs\.?|shs?\.?|tshs?|tzs|ushs?|ugx|usd|us\$|\$|shilingi)?\s*[\d,.\s/=]*(?:k\b)?\s*(?:per\s+(?:month|day|week|hour|annum|year)|monthly|daily|weekly|a\s+(?:month|day|week)|p\.?m\b|kwa\s+(?:mwezi|siku|wiki)|salary|mshahara)`)
	// wageLeadRe: what precedes "pay" names the job's pay ("Salary: pay").
	wageLeadRe = regexp.MustCompile(`(?i)(?:\b(?:salary|mshahara|wages?)\b|\bpay\s*:)[^.!?\n]{0,15}$`)
	// purposeTailRe: what follows the amount says what it buys the seeker
	// ("pay 500 for uniform", "tuma 200 upate kazi", "to secure a slot").
	purposeTailRe = regexp.MustCompile(`(?i)^\s*(?:ksh\.?|kes|kshs\.?|shs?\.?|shilingi|usd|\$)?\s*[\d,.\s/=]*\s*(?:for|upate|kupata|ili\s+upate|to\s+(?:get|secure|book|reserve|register))\b`)
	// sendMoneyTailRe: what follows "send <figure>" makes it money: a
	// currency or money word, or a phone number to send it to.
	sendMoneyTailRe = regexp.MustCompile(`(?i)^[\d,.\s]*(?:ksh|kes|kshs|shs?|shilingi|bob|pesa|m-?pesa|(?:via|kwa|through|on|by)\s+m-?pesa|to\s+\+?0?\d{6,}|to\s+07|to\s+01)`)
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
// false positive (unhide), and the listing is not lost. Scam checks come
// first, then discriminatory restrictions (gender, age, tribe, religion).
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
	if reason := discriminatoryReason(title, description); reason != "" {
		return reason
	}
	return ""
}

// holdReasonFor is HoldReason where scams are: job ads that name no
// employer, or any job ad from a board of informal classifieds
// (Source.Informal). A named company's ad that handles "processing fees"
// is a credit officer's job, not a scam. Discriminatory restrictions are
// checked on every job ad, named employer or not.
func holdReasonFor(kind string, src *domain.Source, company, title, description string) string {
	if kind != "job" {
		return "" // a tender's document fee or a scholarship's application fee
	}
	if !src.Informal && !domain.PlaceholderEmployer(domain.EmployerKey(company)) {
		return discriminatoryReason(title, description)
	}
	return HoldReason(title, description)
}

// asksFee reports whether a paragraph asks the seeker to pay. A named fee
// with its amount always does; otherwise a paragraph that warns about fees
// ("we never ask candidates to pay") asks nothing.
func asksFee(paragraph string) bool {
	if feeAmountRe.MatchString(paragraph) {
		return true
	}
	if warningRe.MatchString(paragraph) {
		return false
	}
	return payTheFeeRe.MatchString(paragraph) || applicantPays(paragraph) || paysAmount(paragraph) || demandsUpfront(paragraph)
}

// demandsUpfront: a sentence asks for money before the job starts without
// a payment verb: something "payable" with an amount (not a wage), money
// to bring, or a deposit that is required.
func demandsUpfront(paragraph string) bool {
	for _, s := range sentenceSplitRe.Split(paragraph, -1) {
		switch {
		case depositRe.MatchString(s), bringAmountRe.MatchString(s):
			return true
		case payableRe.MatchString(s) && sentenceAmountRe.MatchString(s) && !sentenceWageRe.MatchString(s):
			return true
		}
	}
	return false
}

// applicantPays: the applicant pays or sends, and the clause is about
// money ("pay a small fee"), not attention, references or reports.
func applicantPays(text string) bool {
	text = statementRe.ReplaceAllString(text, " ")
	for _, m := range applicantPayRe.FindAllStringSubmatch(text, -1) {
		if moneyWordRe.MatchString(m[1]) || moneyWordRe.MatchString(m[2]) {
			return true
		}
	}
	return false
}

// paysAmount: a payment verb with an amount that the seeker pays: not
// the employer's pay ("We pay 15,000 per month", "Salary: pay 12,000"),
// and for send/tuma money, not a count ("Tuma 2 picha", "send 3
// references").
func paysAmount(text string) bool {
	for _, m := range payAmountRe.FindAllStringSubmatchIndex(text, -1) {
		verb := strings.ToLower(text[m[2]:m[3]])
		before, after := text[:m[0]], text[m[4]:]
		if employerPaysRe.MatchString(before) || wageLeadRe.MatchString(before) || wageWordLeadRe.MatchString(before) ||
			(willPayRe.MatchString(before) && !applicantLeadRe.MatchString(before)) ||
			wageTailRe.MatchString(after) || rateTailRe.MatchString(after) {
			continue
		}
		if verb == "send" || verb == "tuma" {
			figure := text[m[4]:m[5]]
			isCount := figure[0] >= '0' && figure[0] <= '9'
			if isCount && !sendMoneyTailRe.MatchString(after) && !purposeTailRe.MatchString(after) {
				continue
			}
		}
		return true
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
