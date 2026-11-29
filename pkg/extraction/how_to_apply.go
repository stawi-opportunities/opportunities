package extraction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// minHowToApplyRunes skips inference when the description is too short to
// plausibly contain a separate application-instructions section.
const minHowToApplyRunes = 80

// maxHowToApplyInputRunes caps the plain text sent to the model. Apply
// instructions usually sit near the end, so when the text is longer the
// opening and closing segments are sent and the middle is kept as it is.
const maxHowToApplyInputRunes = 8000

// howToApplyOutputTokens caps the model's answer: a JSON list of segment
// numbers is a few dozen tokens.
const howToApplyOutputTokens = 256

// PeelHowToApply separates paywalled application instructions from the
// public description of a listing.
//
// The document is cut into segments (paragraphs, list items, headings,
// lines) without changing a byte, and the model is shown their plain text,
// numbered. It answers only with the numbers of the segments that are
// application instructions. Those segments, verbatim, become howToApply; the
// rest, verbatim, stay the public description. The model never rewrites the
// text, so it cannot invent or drop details, and its answer is a few tokens
// instead of the whole document again: that answer length was what bounded
// peel throughput.
//
// Text with no sign of application instructions (no apply wording, e-mail
// address or link) is returned as is without a model call. A model or parse
// failure returns the original description and an error.
func (e *Extractor) PeelHowToApply(ctx context.Context, title, kind, description string) (cleanDescription, howToApply string, err error) {
	desc := strings.TrimSpace(description)
	if desc == "" {
		return "", "", nil
	}
	if utf8.RuneCountInString(desc) < minHowToApplyRunes {
		return desc, "", nil
	}
	segs := segmentDocument(desc)
	if !mayHoldApplyInstructions(segs) {
		return desc, "", nil
	}
	if e == nil || e.llm == nil {
		return desc, "", fmt.Errorf("extraction: peel how_to_apply: no LLM configured")
	}

	numbered, sent := numberSegments(segs, maxHowToApplyInputRunes)
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "job"
	}
	prompt := howToApplyPeelPrompt + "\n\n" +
		"kind: " + kind + "\n" +
		"title: " + strings.TrimSpace(title) + "\n\n" +
		"Segments:\n" + numbered

	var raw string
	if c, ok := e.llm.(cappedLLM); ok {
		raw, err = c.CompleteCapped(ctx, prompt, howToApplyOutputTokens)
	} else {
		raw, err = e.llm.Complete(ctx, prompt)
	}
	if err != nil {
		return desc, "", fmt.Errorf("extraction: peel how_to_apply: %w", err)
	}
	picked, err := parseHowToApplySelection(raw, sent)
	if err != nil {
		return desc, "", fmt.Errorf("extraction: peel how_to_apply parse: %w", err)
	}
	clean, how := splitSegments(segs, picked)
	if clean == "" {
		// Every segment was picked: refuse to blank the public description.
		return desc, "", errAllSegmentsPicked
	}
	return clean, how, nil
}

// errAllSegmentsPicked: the model marked the whole document as application
// instructions, which would leave no public description.
var errAllSegmentsPicked = errors.New("extraction: peel how_to_apply: model picked every segment")

const howToApplyPeelPrompt = `You mark the application instructions in an opportunity listing for a job board paywall.

The listing is given as numbered segments. Return ONLY a JSON object:
  {"how_to_apply": [segment numbers]}
listing every segment that is an application instruction, or [] if there are none.

An application instruction says how to apply: how or where to submit, the
application process, "send your CV to…", "apply via…", "click apply and…",
e-mail or contact details for applications, a checklist of documents to submit,
a submission deadline phrased as an instruction, and the heading of a section
made only of such segments (e.g. "How to apply").

Not instructions (never list them): the role summary, responsibilities,
requirements, qualifications, benefits, salary, location, company description,
and the posting date alone. If the listing only has an apply button or link and
no instructional text, return [].

Never list every segment. Never wrap the JSON in code fences.`

// segment is a run of the document, kept byte for byte. text is its plain
// text as shown to the model; "" means markup or blank space only.
type segment struct {
	raw  string
	text string
}

var (
	// openBlockRe: a segment starts before an opening block tag.
	openBlockRe = regexp.MustCompile(`(?i)<(?:p|div|ul|ol|li|h[1-6]|table|thead|tbody|tr|blockquote|dl|dt|dd|section|article|header|footer|pre)\b[^>]*>`)
	// openContainerRe: a container's opening tag is a segment of its own,
	// so removing the text after it never removes the tag.
	openContainerRe = regexp.MustCompile(`(?i)<(?:div|ul|ol|table|thead|tbody|blockquote|dl|section|article|header|footer)\b[^>]*>`)
	// closeContainerRe: likewise a container's closing tag.
	closeContainerRe = regexp.MustCompile(`(?i)</(?:div|ul|ol|table|thead|tbody|blockquote|dl|section|article|header|footer)\s*>`)
	// closeBlockRe: a segment ends after a closing block tag, <br> or <hr>.
	closeBlockRe = regexp.MustCompile(`(?i)</(?:p|div|ul|ol|li|h[1-6]|table|thead|tbody|tr|blockquote|dl|dt|dd|section|article|header|footer|pre)\s*>|<br\s*/?>|<hr\b[^>]*>`)
	anyTagRe     = regexp.MustCompile(`<[^>]*>`)
	// emptyBlockRe: a block left with no content once segments are removed.
	emptyBlockRe = regexp.MustCompile(`(?i)<(p|div|ul|ol|li|h[1-6]|blockquote|dl|dt|dd|section|table|thead|tbody|tr)\b[^>]*>\s*</(?:p|div|ul|ol|li|h[1-6]|blockquote|dl|dt|dd|section|table|thead|tbody|tr)\s*>`)
	blankLinesRe = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)
)

// segmentDocument cuts an HTML, Markdown or plain-text document into
// segments whose raw parts concatenate back to the document exactly.
func segmentDocument(doc string) []segment {
	cuts := map[int]struct{}{0: {}, len(doc): {}}
	for _, m := range openBlockRe.FindAllStringIndex(doc, -1) {
		cuts[m[0]] = struct{}{}
	}
	for _, m := range openContainerRe.FindAllStringIndex(doc, -1) {
		cuts[m[1]] = struct{}{}
	}
	for _, m := range closeContainerRe.FindAllStringIndex(doc, -1) {
		cuts[m[0]] = struct{}{}
	}
	for _, m := range closeBlockRe.FindAllStringIndex(doc, -1) {
		cuts[m[1]] = struct{}{}
	}
	for i := 0; i < len(doc); i++ {
		if doc[i] == '\n' {
			cuts[i+1] = struct{}{}
		}
	}
	at := make([]int, 0, len(cuts))
	for c := range cuts {
		at = append(at, c)
	}
	sort.Ints(at)
	segs := make([]segment, 0, len(at))
	for i := 1; i < len(at); i++ {
		raw := doc[at[i-1]:at[i]]
		segs = append(segs, segment{raw: raw, text: plainText(raw)})
	}
	return segs
}

// plainText is the visible text of a fragment, whitespace collapsed.
func plainText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(anyTagRe.ReplaceAllString(s, " "))), " ")
}

// applySignalRe matches wording that application instructions use, in the
// languages the boards publish in. A document matching none of it, with no
// e-mail address and no link, has no instructions to peel.
var applySignalRe = regexp.MustCompile(`(?i)appl(?:y|ied|ying|ication|icant)|submi(?:t|ssion)|\bsend\b|\bcv\b|r[ée]sum[ée]|curriculum|cover letter|motivation|\bcontact|deadline|e-?mail|how to|register|registration|sign up|nominat|interested candidates|postul|candidat|envoy|enviar|solicit|aplica|inscri|bewerb|maombi|\btuma\b|\bomba\b|wasiliana|tarehe ya mwisho`)

// mayHoldApplyInstructions reports whether the document has any sign of
// application instructions: apply wording, an e-mail address or a link.
func mayHoldApplyInstructions(segs []segment) bool {
	for _, s := range segs {
		if strings.Contains(s.raw, "@") || strings.Contains(s.raw, "href") ||
			strings.Contains(s.text, "http") || strings.Contains(s.text, "www.") ||
			applySignalRe.MatchString(s.text) {
			return true
		}
	}
	return false
}

// numberSegments renders the text segments as "[n] text" lines, numbered by
// their index in segs. When the text is longer than maxRunes the opening 60%
// and closing 40% are sent and an omission marker stands for the middle.
// sent holds the numbers the model was shown.
func numberSegments(segs []segment, maxRunes int) (string, map[int]bool) {
	var idx []int
	total := 0
	for i, s := range segs {
		if s.text != "" {
			idx = append(idx, i)
			total += utf8.RuneCountInString(s.text)
		}
	}
	sent := make(map[int]bool, len(idx))
	var b strings.Builder
	line := func(i int) {
		sent[i] = true
		b.WriteString("[" + strconv.Itoa(i) + "] " + segs[i].text + "\n")
	}
	if total <= maxRunes {
		for _, i := range idx {
			line(i)
		}
		return b.String(), sent
	}
	headBudget := maxRunes * 3 / 5
	used, head := 0, 0
	for head < len(idx) {
		n := utf8.RuneCountInString(segs[idx[head]].text)
		if used+n > headBudget && head > 0 {
			break
		}
		used += n
		head++
	}
	tailBudget := maxRunes - used
	tail := len(idx)
	for tail > head {
		n := utf8.RuneCountInString(segs[idx[tail-1]].text)
		if n > tailBudget && tail < len(idx) {
			break
		}
		tailBudget -= n
		tail--
	}
	for _, i := range idx[:head] {
		line(i)
	}
	if tail > head {
		b.WriteString("[...]\n")
	}
	for _, i := range idx[tail:] {
		line(i)
	}
	return b.String(), sent
}

// parseHowToApplySelection reads the model's answer: {"how_to_apply": [...]}
// with numbers, numeric strings or "a-b" ranges. Numbers the model was not
// shown are ignored.
func parseHowToApplySelection(raw string, sent map[int]bool) (map[int]bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty model response")
	}
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)

	var out struct {
		HowToApply *[]json.RawMessage `json:"how_to_apply"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out.HowToApply == nil {
		return nil, fmt.Errorf("answer has no how_to_apply list")
	}
	picked := map[int]bool{}
	for _, item := range *out.HowToApply {
		lo, hi, err := selectionItem(item)
		if err != nil {
			return nil, err
		}
		if hi-lo > len(sent) {
			hi = lo + len(sent)
		}
		for i := lo; i <= hi; i++ {
			if sent[i] {
				picked[i] = true
			}
		}
	}
	return picked, nil
}

// selectionItem parses one list entry: 3, "3" or "3-5".
func selectionItem(item json.RawMessage) (lo, hi int, err error) {
	var n int
	if json.Unmarshal(item, &n) == nil {
		return n, n, nil
	}
	var s string
	if err := json.Unmarshal(item, &s); err != nil {
		return 0, 0, fmt.Errorf("segment %s is not a number", string(item))
	}
	s = strings.Trim(strings.TrimSpace(s), "[]")
	a, b, isRange := strings.Cut(s, "-")
	if lo, err = strconv.Atoi(strings.TrimSpace(a)); err != nil {
		return 0, 0, fmt.Errorf("segment %q is not a number", s)
	}
	if !isRange {
		return lo, lo, nil
	}
	if hi, err = strconv.Atoi(strings.TrimSpace(b)); err != nil || hi < lo {
		return 0, 0, fmt.Errorf("segment range %q is invalid", s)
	}
	return lo, hi, nil
}

// splitSegments joins the unpicked segments into the public description and
// the picked ones into the instructions. Markup-only segments (tags, blank
// lines) stay in the description and also go to the instructions when a
// neighbouring text segment was picked, so a picked list item keeps its list.
// HTML is then re-balanced (a tag whose partner went to the other side is
// closed or dropped) and blocks left empty are removed. clean is "" when no
// visible text is left in it.
func splitSegments(segs []segment, picked map[int]bool) (clean, how string) {
	prevPicked := make([]bool, len(segs))
	nextPicked := make([]bool, len(segs))
	last := false
	for i, s := range segs {
		prevPicked[i] = last
		if s.text != "" {
			last = picked[i]
		}
	}
	last = false
	for i := len(segs) - 1; i >= 0; i-- {
		nextPicked[i] = last
		if segs[i].text != "" {
			last = picked[i]
		}
	}
	var pub, ins strings.Builder
	isHTML := false
	for i, s := range segs {
		if !isHTML && anyTagRe.MatchString(s.raw) {
			isHTML = true
		}
		switch {
		case s.text == "":
			pub.WriteString(s.raw)
			if prevPicked[i] || nextPicked[i] {
				ins.WriteString(s.raw)
			}
		case picked[i]:
			ins.WriteString(s.raw)
		default:
			pub.WriteString(s.raw)
		}
	}
	clean = tidyFragment(pub.String(), isHTML)
	if plainText(clean) == "" {
		clean = ""
	}
	how = tidyFragment(ins.String(), isHTML)
	if plainText(how) == "" {
		how = ""
	}
	return clean, how
}

// tidyFragment re-balances HTML, drops blocks left empty and collapses
// blank lines.
func tidyFragment(s string, isHTML bool) string {
	if isHTML {
		s = balanceHTML(s)
	}
	for {
		next := emptyBlockRe.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = next
	}
	return strings.TrimSpace(blankLinesRe.ReplaceAllString(s, "\n\n"))
}

// balanceHTML parses an HTML fragment and renders it back, which closes
// tags left open and drops closing tags left without their opening one;
// list items left without a list are wrapped in one.
func balanceHTML(s string) string {
	nodes, err := xhtml.ParseFragment(strings.NewReader(s), &xhtml.Node{Type: xhtml.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return s
	}
	var b strings.Builder
	var list *xhtml.Node
	for _, n := range nodes {
		if n.Type == xhtml.ElementNode && n.DataAtom == atom.Li {
			// A list item whose list stayed on the other side gets one.
			if list == nil {
				list = &xhtml.Node{Type: xhtml.ElementNode, Data: "ul", DataAtom: atom.Ul}
			}
			list.AppendChild(n)
			continue
		}
		if list != nil {
			if err := xhtml.Render(&b, list); err != nil {
				return s
			}
			list = nil
		}
		if err := xhtml.Render(&b, n); err != nil {
			return s
		}
	}
	if list != nil {
		if err := xhtml.Render(&b, list); err != nil {
			return s
		}
	}
	return b.String()
}
