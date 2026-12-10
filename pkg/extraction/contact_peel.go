package extraction

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/stawi-opportunities/opportunities/pkg/redact"
)

// The deterministic peel splits contact details and application
// instructions off a description without a model. It is the fallback for
// every listing the model peel has not handled (pending, failed, never
// peeled, edited since): job posts never show contacts, and how to apply is
// subscriber-only, whatever state the model peel is in.
var (
	// applyHeadingRe: a heading that opens the application instructions;
	// everything under it, up to the next heading, is instructions.
	applyHeadingRe = regexp.MustCompile(`(?i)how\s+to\s+apply|to\s+apply|apply\s+now|application\s+(?:procedure|process|instructions|method|details|guidelines)|(?:mode|method)\s+of\s+application|contact\s+(?:us|details|information|person)|^\s*contacts?\s*:?\s*$|jinsi\s+ya\s+kuomba|maombi|comment\s+postuler|candidature`)
	// applyInstructionRe: a sentence telling the reader how to apply.
	applyInstructionRe = regexp.MustCompile(`(?i)` +
		wordStart + `(?:send|submit|forward|e-?mail|deliver|drop|bring|whats\s?app|sms|text|tuma|leta|envoy\w*|enviar|adresse\w*)` + wordEnd +
		`[^.!?\n]{0,80}?` + wordStart + `(?:cv|c\.v|resume|r[ée]sum[ée]|curriculum|applications?|documents|certificates|testimonials|copies|maombi|candidature|dossier)` + wordEnd +
		`|` + wordStart + `apply\s+(?:via|through|by|on|at|online|using|to|with|in\s+person)` + wordEnd +
		`|` + wordStart + `applications?\s+(?:should|must|can|may|are\s+to)\s+be\s+(?:sent|submitted|made|delivered|addressed|emailed)` +
		`|` + wordStart + `(?:interested|qualified|suitable)\s+(?:candidates|applicants|persons|individuals|people)` + wordEnd +
		`|` + wordStart + `(?:how\s+to\s+apply|jinsi\s+ya\s+kuomba|comment\s+postuler)` + wordEnd)
	// sentenceEndRe ends a sentence: . ! or ? followed by white space.
	sentenceEndRe = regexp.MustCompile(`[.!?]+\s+`)
	// wrapperOpenRe: the one block tag a simple segment is wrapped in.
	wrapperOpenRe = regexp.MustCompile(`^<([a-zA-Z][a-zA-Z0-9]*)\b[^>]*>`)
)

// DeterministicPeel splits description into the part the public may see and
// the application instructions (subscriber-only), without a model:
//
//   - a heading such as "How to apply" or "To apply:" and everything under it
//     up to the next heading;
//   - every segment (paragraph, list item, line) with a contact detail
//     (redact.HasContact: e-mail, phone, WhatsApp or Telegram link, mailto:
//     or tel:) or an application instruction ("send your CV to", "apply
//     via", "interested candidates");
//
// A picked segment that is one plain paragraph keeps its other sentences
// public, so a one-paragraph informal ad ("House help needed ... Call 0722
// ...") keeps its description. As a last guard, any contact detail still in
// the public part is masked (redact.Contacts). public is "" when nothing but
// instructions is left; the caller shows a placeholder then.
func DeterministicPeel(description string) (public, howToApply string) {
	desc := strings.TrimSpace(description)
	if desc == "" {
		return "", ""
	}
	segs := segmentDocument(desc)
	picked, section := deterministicPicks(segs)

	out := make([]segment, 0, len(segs))
	outPicked := make(map[int]bool, len(picked))
	for i, s := range segs {
		if !picked[i] {
			out = append(out, s)
			continue
		}
		if !section[i] {
			if kept, moved, ok := splitSentences(s); ok {
				out = append(out, newSegment(kept))
				outPicked[len(out)] = true
				out = append(out, newSegment(moved))
				continue
			}
		}
		outPicked[len(out)] = true
		out = append(out, s)
	}
	clean, how := splitSegments(out, outPicked)
	clean = redact.Contacts(clean)
	if plainText(clean) == "" {
		clean = ""
	}
	return clean, how
}

// deterministicPicks marks the instruction segments; section marks those
// picked because they sit under an apply heading (they go whole).
func deterministicPicks(segs []segment) (picked, section map[int]bool) {
	picked, section = map[int]bool{}, map[int]bool{}
	under := false
	for i, s := range segs {
		if s.text == "" {
			continue
		}
		if isHeading(s) {
			under = applyHeadingRe.MatchString(s.visible)
			if under {
				picked[i], section[i] = true, true
				continue
			}
		}
		switch {
		case under:
			picked[i], section[i] = true, true
		case holdsContact(s.raw) || holdsContact(s.text) || mayInstruct(s.text):
			picked[i] = true
		}
	}
	return picked, section
}

// holdsContact reports whether raw holds a contact detail in any spelling
// redact knows; callers also pass the plain text, where markup no longer
// splits a number.
func holdsContact(raw string) bool {
	if redact.HasContact(raw) {
		return true
	}
	// Entity-escaped text (also double-escaped): look again decoded.
	return strings.Contains(raw, "&") && redact.HasContact(normalizeForSignals(raw))
}

// instructionWords are the literal words applyInstructionRe needs; a text
// with none of them is not matched against it (it is costly on long text).
var instructionWords = []string{"send", "submit", "forward", "mail", "deliver", "drop", "bring", "whats", "sms", "text",
	"tuma", "leta", "envoy", "enviar", "adress", "apply", "applica", "interested", "qualified", "suitable", "jinsi", "postuler"}

// mayInstruct reports whether text holds an application instruction.
func mayInstruct(text string) bool {
	low := strings.ToLower(text)
	for _, w := range instructionWords {
		if strings.Contains(low, w) {
			return applyInstructionRe.MatchString(text)
		}
	}
	return false
}

// isInstruction reports whether a sentence is (part of) the instructions.
func isInstruction(sentence string) bool {
	return holdsContact(sentence) || mayInstruct(html.UnescapeString(sentence))
}

// splitSentences splits a segment that is one plain paragraph (plain text,
// or one block element holding only text) into the sentences that stay
// public and those that are instructions. ok is false when the segment has
// inline markup, or when its sentences all fall on one side.
func splitSentences(s segment) (kept, moved string, ok bool) {
	raw := s.raw
	body := strings.TrimSpace(raw)
	lead := raw[:strings.Index(raw, body)]
	trail := raw[len(lead)+len(body):]
	open, close := "", ""
	if m := wrapperOpenRe.FindStringSubmatch(body); m != nil {
		closing := "</" + m[1] + ">"
		if !strings.HasSuffix(strings.ToLower(body), strings.ToLower(closing)) {
			return "", "", false
		}
		open, close = m[0], body[len(body)-len(closing):]
		body = body[len(open) : len(body)-len(closing)]
	}
	if strings.ContainsAny(body, "<>") {
		return "", "", false
	}
	var keep, move []string
	for _, sent := range sentences(body) {
		if isInstruction(sent) {
			move = append(move, sent)
		} else {
			keep = append(keep, sent)
		}
	}
	if len(keep) == 0 || len(move) == 0 {
		return "", "", false
	}
	kept = lead + open + strings.Join(keep, " ") + close + trail
	moved = open + strings.Join(move, " ") + close + "\n"
	return kept, moved, true
}

// sentences cuts text at sentence ends, keeping the punctuation.
func sentences(text string) []string {
	var out []string
	pos := 0
	for _, m := range sentenceEndRe.FindAllStringIndex(text, -1) {
		if sent := strings.TrimSpace(text[pos:m[1]]); sent != "" {
			out = append(out, sent)
		}
		pos = m[1]
	}
	if sent := strings.TrimSpace(text[pos:]); sent != "" {
		out = append(out, sent)
	}
	return out
}

// snippetSourceBytes bounds the text PublicSnippetText peels: a snippet is
// the opening of the description, so the rest is never read.
const snippetSourceBytes = 1536

// PublicSnippetText is the opening of the public part of description
// (DeterministicPeel) as plain text, at most maxRunes runes, cut at a word.
// Only about the first snippetSourceBytes are read, cut back to a line, tag
// or sentence end so a contact detail is never cut in half.
func PublicSnippetText(description string, maxRunes int) string {
	src := description
	if len(src) > snippetSourceBytes {
		// Cut at a line, tag or sentence end; with none, read it all.
		head := src[:snippetSourceBytes]
		if i := max(strings.LastIndexAny(head, "\n>"), strings.LastIndex(head, ". ")); i > 0 {
			src = redact.TrimTrailingNumber(head[:i+1])
		}
	}
	public, _ := DeterministicPeel(src)
	text := plainText(public)
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	cut := string([]rune(text)[:maxRunes])
	if i := strings.LastIndex(cut, " "); i > len(cut)/2 {
		cut = cut[:i]
	}
	return cut + "…"
}
