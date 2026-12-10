package redact

import (
	"regexp"
	"strings"
)

// ContactPlaceholder replaces every contact detail Contacts removes from a
// public listing. Contacts are subscriber-only, so the placeholder says
// where they went.
const ContactPlaceholder = "[contact for subscribers]"

// Contact-detail patterns for public listing text (plain, Markdown or HTML).
// They are deterministic and err towards masking: a listing that shows a
// number or address to everyone gives away what subscribers pay for.
var (
	// messagingLinkRe: WhatsApp and Telegram chat links, with or without a
	// scheme; the rest of the link (number, group code) goes with it.
	messagingLinkRe = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?(?:wa\.me|(?:api|chat|web)\.whatsapp\.com|whatsapp\.com/send|t\.me|telegram\.me)/[^\s"'<>]*`)
	// contactSchemeRe: mailto:, tel:, sms: and similar link targets.
	contactSchemeRe = regexp.MustCompile(`(?i)\b(?:mailto|tel|sms|callto|whatsapp|viber):[^\s"'<>]+`)

	// atRe is an "@" in any of the spellings listings use to hide it.
	atRe = `(?:@|＠|﹫|&#0*64;|&#[xX]0*40;|&commat;|%40|\s*[\[({]\s*(?i:at)\s*[\])}]\s*)`
	// dotRe is a "." or a bracketed "dot".
	dotRe   = `(?:\.|\s*[\[({]\s*(?i:dot)\s*[\])}]\s*)`
	emailRe = regexp.MustCompile(`[\pL\pN._%+'-]+` + atRe + `[\pL\pN-]+(?:` + dotRe + `[\pL\pN-]+)+`)
	// spelledEmailRe: "jobs at acme dot com".
	spelledEmailRe = regexp.MustCompile(`(?i)[\pL\pN._%+-]+\s+at\s+[\pL\pN-]+(?:\s+dot\s+[\pL\pN-]+)*\s+dot\s+[a-z]{2,6}\b`)

	// phoneCandidateRe is a run that could be a telephone number: digits
	// with spaces (also &nbsp;), dots, dashes and parentheses, optionally
	// led by "+" or "(". validPhone decides.
	phoneCandidateRe = regexp.MustCompile(`\(?\+?\(?\d(?:[\s\x{a0}().\-]|&nbsp;|&#0*160;|\d){5,}\d`)
	// phoneKeywordRe: a word announcing a number just before it ("call",
	// "tel", "WhatsApp", Swahili "piga simu", French "appel").
	phoneKeywordRe = regexp.MustCompile(`(?i)(?:call|tel|phone|mobile|cell|whats\s?app|sms|text|contact|piga|simu|appel|ring|dial|reach)[^\d]{0,12}$`)
	digitRe        = regexp.MustCompile(`\d`)
	// africanCCRe: an African country calling code written without "+"
	// (254722123456, 2348031234567, 27821234567).
	africanCCRe = regexp.MustCompile(`^(?:2[0-6]\d|27)`)
	// emptyContactHrefRe: an href whose target was masked; the attribute
	// is dropped so no broken link is left behind.
	emptyContactHrefRe = regexp.MustCompile(`\s+href\s*=\s*(?:"` + regexp.QuoteMeta(ContactPlaceholder) + `"|'` + regexp.QuoteMeta(ContactPlaceholder) + `'|` + regexp.QuoteMeta(ContactPlaceholder) + `)`)
)

// phoneContextBytes is how far before a bare number Contacts looks for a
// word announcing it.
const phoneContextBytes = 32

// Contacts returns s with every contact detail replaced by
// ContactPlaceholder: e-mail addresses (also written with [at], (at), "at
// ... dot", &#64; or a full-width @), telephone numbers in the international
// (+254 712 345 678, 00254..., 254712345678) and national (0722 123 456, 0803
// 123 4567, 082 123 4567) formats, numbers announced by "call", "tel",
// "WhatsApp" and the like, mailto:/tel: links and WhatsApp or Telegram chat
// links. Salaries, dates, years and reference numbers are kept.
func Contacts(s string) string {
	spans := contactSpans(s)
	if len(spans) == 0 {
		return s
	}
	return emptyContactHrefRe.ReplaceAllString(maskWith(s, spans, ContactPlaceholder), "")
}

// HasContact reports whether Contacts would change s.
func HasContact(s string) bool { return len(contactSpans(s)) > 0 }

func contactSpans(s string) [][2]int {
	if s == "" {
		return nil
	}
	var spans [][2]int
	low := strings.ToLower(s)
	// Each pattern runs only when its literal part is present: the patterns
	// open with a letter class that matches almost anywhere, and a long
	// description would otherwise be scanned from every letter.
	for _, p := range []struct {
		re   *regexp.Regexp
		hint []string
	}{
		{messagingLinkRe, []string{"wa.me", "whatsapp.com", "t.me/", "telegram.me"}},
		{contactSchemeRe, []string{"mailto:", "tel:", "sms:", "callto:", "whatsapp:", "viber:"}},
		{emailRe, []string{"@", "＠", "﹫", "&#", "&commat;", "%40", "at]", "at ]", "at)", "at )", "at}", "at }"}},
		{spelledEmailRe, []string{" dot "}},
	} {
		if !containsAny(low, p.hint) {
			continue
		}
		for _, m := range p.re.FindAllStringIndex(s, -1) {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	if !strings.ContainsAny(s, "0123456789") {
		return spans
	}
	for _, m := range phoneCandidateRe.FindAllStringIndex(s, -1) {
		from := max(0, m[0]-phoneContextBytes)
		if validPhone(s[m[0]:m[1]], s[from:m[0]]) {
			spans = append(spans, [2]int{m[0], m[1]})
		}
	}
	return spans
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// validPhone reports whether the candidate run is a telephone number; before
// is the text just ahead of it.
func validPhone(run, before string) bool {
	digits := strings.Join(digitRe.FindAllString(run, -1), "")
	n := len(digits)
	lead := strings.TrimLeft(run, "(")
	switch {
	case strings.HasPrefix(lead, "+"):
		return n >= 8
	case strings.HasPrefix(digits, "00"):
		return n >= 10
	case strings.HasPrefix(digits, "0"):
		// National numbers with a trunk 0 are 9 to 11 digits; a longer
		// run is two numbers written one after the other.
		return n >= 9
	case n >= 11 && n <= 13 && africanCCRe.MatchString(digits):
		return true
	case n >= 9 && n <= 15 && phoneKeywordRe.MatchString(before):
		return true
	}
	return false
}

// maskWith replaces each merged span of s with placeholder.
func maskWith(s string, spans [][2]int, placeholder string) string {
	merged := mergeSpans(spans)
	var b strings.Builder
	pos := 0
	for _, sp := range merged {
		b.WriteString(s[pos:sp[0]])
		b.WriteString(placeholder)
		pos = sp[1]
	}
	b.WriteString(s[pos:])
	return b.String()
}
