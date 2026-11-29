package extraction

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

type peelLLM struct {
	response string
	err      error
	calls    int
	last     string
	capped   int64
}

func (f *peelLLM) Complete(_ context.Context, prompt string) (string, error) {
	f.calls++
	f.last = prompt
	if f.err != nil {
		return "", f.err
	}
	return f.response, nil
}

// cappedPeelLLM also offers CompleteCapped, like the production chat client.
type cappedPeelLLM struct{ peelLLM }

func (f *cappedPeelLLM) CompleteCapped(ctx context.Context, prompt string, maxTokens int64) (string, error) {
	f.capped = maxTokens
	return f.Complete(ctx, prompt)
}

const roleHTML = `<h2>About the role</h2><p>We need a strong engineer to build and run the payment systems used by our customers.</p>` +
	`<ul><li>Five years of Go</li><li>Postgres experience</li></ul>` +
	`<h2>How to apply</h2><p>Email <a href="mailto:careers@acme.test">careers@acme.test</a> with your CV.</p>` +
	`<ul><li>Subject: Engineer</li><li>Deadline: 1 March</li></ul>`

// segmentNumber returns the number the prompt shows for the segment whose
// text contains needle.
func segmentNumber(t *testing.T, doc, needle string) int {
	t.Helper()
	for i, s := range segmentDocument(doc) {
		if s.text != "" && strings.Contains(s.text, needle) {
			return i
		}
	}
	t.Fatalf("no segment contains %q", needle)
	return -1
}

func TestPeelHowToApply_SplitsPickedSegmentsVerbatim(t *testing.T) {
	llm := &cappedPeelLLM{}
	ids := []int{
		segmentNumber(t, roleHTML, "How to apply"),
		segmentNumber(t, roleHTML, "Email careers"),
		segmentNumber(t, roleHTML, "Subject"),
		segmentNumber(t, roleHTML, "Deadline"),
	}
	llm.response = `{"how_to_apply":[` + itoaList(ids) + `]}`
	e := &Extractor{llm: llm}

	clean, how, err := e.PeelHowToApply(context.Background(), "Engineer", "job", roleHTML)
	if err != nil {
		t.Fatal(err)
	}
	wantClean := `<h2>About the role</h2><p>We need a strong engineer to build and run the payment systems used by our customers.</p>` +
		`<ul><li>Five years of Go</li><li>Postgres experience</li></ul>`
	if clean != wantClean {
		t.Fatalf("clean:\n got %q\nwant %q", clean, wantClean)
	}
	wantHow := `<h2>How to apply</h2><p>Email <a href="mailto:careers@acme.test">careers@acme.test</a> with your CV.</p>` +
		`<ul><li>Subject: Engineer</li><li>Deadline: 1 March</li></ul>`
	if how != wantHow {
		t.Fatalf("how:\n got %q\nwant %q", how, wantHow)
	}
	if llm.calls != 1 || llm.capped != howToApplyOutputTokens {
		t.Fatalf("calls=%d capped=%d", llm.calls, llm.capped)
	}
	if !strings.Contains(llm.last, "kind: job") || !strings.Contains(llm.last, "title: Engineer") {
		t.Fatalf("prompt missing kind/title: %q", llm.last)
	}
	if strings.Contains(llm.last, "<p>") || strings.Contains(llm.last, "href") {
		t.Fatal("the model is shown plain text, not markup")
	}
}

func TestPeelHowToApply_MarkdownLines(t *testing.T) {
	doc := "## Role\n\nWe need a strong engineer to build and run the payment systems for customers.\n\n" +
		"## How to Apply\n\nSend your CV to jobs@acme.test before Friday.\n"
	llm := &peelLLM{}
	llm.response = `{"how_to_apply":["` + itoaList([]int{segmentNumber(t, doc, "How to Apply")}) + `-` +
		itoaList([]int{segmentNumber(t, doc, "Send your CV")}) + `"]}`
	clean, how, err := (&Extractor{llm: llm}).PeelHowToApply(context.Background(), "Engineer", "job", doc)
	if err != nil {
		t.Fatal(err)
	}
	if clean != "## Role\n\nWe need a strong engineer to build and run the payment systems for customers." {
		t.Fatalf("clean=%q", clean)
	}
	if how != "## How to Apply\n\nSend your CV to jobs@acme.test before Friday." {
		t.Fatalf("how=%q", how)
	}
}

func TestPeelHowToApply_ShortSkipsLLM(t *testing.T) {
	llm := &peelLLM{response: `{"how_to_apply":[0]}`}
	e := &Extractor{llm: llm}
	clean, how, err := e.PeelHowToApply(context.Background(), "T", "job", "short")
	if err != nil {
		t.Fatal(err)
	}
	if clean != "short" || how != "" {
		t.Fatalf("got %q %q", clean, how)
	}
	if llm.calls != 0 {
		t.Fatalf("LLM should not run for short body, calls=%d", llm.calls)
	}
}

// Text with no apply wording, address or link has nothing to peel: no
// model call, the text stays public as it is.
func TestPeelHowToApply_NoSignalSkipsLLM(t *testing.T) {
	llm := &peelLLM{response: `{"how_to_apply":[0]}`}
	body := "<p>" + strings.Repeat("The team builds payment systems used across the region every day. ", 4) + "</p>"
	clean, how, err := (&Extractor{llm: llm}).PeelHowToApply(context.Background(), "Role", "job", body)
	if err != nil {
		t.Fatal(err)
	}
	if clean != body || how != "" || llm.calls != 0 {
		t.Fatalf("clean=%q how=%q calls=%d", clean, how, llm.calls)
	}
}

func TestMayHoldApplyInstructions(t *testing.T) {
	for doc, want := range map[string]bool{
		"Great team, great pay, hybrid work.":                   false,
		"Interested candidates should send a CV.":               true,
		"Reach jobs@acme.test":                                  true,
		`See <a href="https://acme.test/jobs/1">the form</a>`:   true,
		"Visit www.acme.test for more":                          true,
		"Postulez avant le 3 mars.":                             true,
		"Bewerben Sie sich jetzt.":                              true,
		"Tuma maombi yako kabla ya tarehe ya mwisho.":           true,
		"Envíe su solicitud antes del viernes.":                 true,
		"Applications close on Friday.":                         true,
		"Responsibilities include planning and reporting work.": false,
	} {
		if got := mayHoldApplyInstructions(segmentDocument(doc)); got != want {
			t.Errorf("mayHoldApplyInstructions(%q) = %v, want %v", doc, got, want)
		}
	}
}

func TestPeelHowToApply_EmptyListKeepsEverything(t *testing.T) {
	llm := &peelLLM{response: `{"how_to_apply":[]}`}
	clean, how, err := (&Extractor{llm: llm}).PeelHowToApply(context.Background(), "Role", "job", roleHTML)
	if err != nil {
		t.Fatal(err)
	}
	if how != "" || clean != roleHTML {
		t.Fatalf("clean=%q how=%q", clean, how)
	}
}

// Picking every segment would blank the public description: refused as a
// content failure.
func TestPeelHowToApply_RefusesBlankDescription(t *testing.T) {
	var all []int
	for i, s := range segmentDocument(roleHTML) {
		if s.text != "" {
			all = append(all, i)
		}
	}
	llm := &peelLLM{response: `{"how_to_apply":[` + itoaList(all) + `]}`}
	clean, how, err := (&Extractor{llm: llm}).PeelHowToApply(context.Background(), "Role", "job", roleHTML)
	if err == nil || IsUnavailable(err) {
		t.Fatalf("err=%v, want a content failure", err)
	}
	if clean != roleHTML || how != "" {
		t.Fatalf("clean=%q how=%q", clean, how)
	}
}

func TestParseHowToApplySelection(t *testing.T) {
	sent := map[int]bool{1: true, 2: true, 3: true, 5: true}
	tests := []struct {
		raw     string
		want    []int
		wantErr bool
	}{
		{raw: `{"how_to_apply":[1,3]}`, want: []int{1, 3}},
		{raw: "```json\n{\"how_to_apply\":[\"2\",\"3-5\"]}\n```", want: []int{2, 3, 5}},
		{raw: `{"how_to_apply":[99, 4]}`, want: nil}, // not shown / structural
		{raw: `{"how_to_apply":["0-2147483647"]}`, want: []int{1, 2, 3}},
		{raw: `{"how_to_apply":[]}`, want: nil},
		{raw: `{"description":"x"}`, wantErr: true},
		{raw: `{"how_to_apply":["five"]}`, wantErr: true},
		{raw: `{"how_to_apply":["5-2"]}`, wantErr: true},
		{raw: `not json`, wantErr: true},
		{raw: ``, wantErr: true},
	}
	for _, tc := range tests {
		got, err := parseHowToApplySelection(tc.raw, sent)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: want error, got %v", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.raw, err)
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("%q: got %v want %v", tc.raw, got, tc.want)
		}
		for _, i := range tc.want {
			if !got[i] {
				t.Errorf("%q: missing %d in %v", tc.raw, i, got)
			}
		}
	}
}

// Segments are lossless: they concatenate back to the document.
func TestSegmentDocument_Lossless(t *testing.T) {
	for _, doc := range []string{
		roleHTML,
		"## A\n\ntext\n\n- one\n- two\n",
		"<div><p>a<br>b</p><table><tr><td>x</td></tr></table></div>",
		"plain text with no breaks at all",
		"<P CLASS=x>Upper</P>\r\n<BR/>tail",
	} {
		var b strings.Builder
		for _, s := range segmentDocument(doc) {
			b.WriteString(s.raw)
		}
		if b.String() != doc {
			t.Fatalf("segments of %q join to %q", doc, b.String())
		}
	}
	// Container tags stand alone, so dropping the text after them keeps them.
	for _, s := range segmentDocument("<div>Intro text</div>") {
		if s.raw == "<div>Intro text</div>" {
			t.Fatal("container opening tag was not split off")
		}
	}
}

// A long document sends its opening and its closing (where instructions
// usually are) within the budget.
func TestNumberSegments_KeepsHeadAndTail(t *testing.T) {
	var b strings.Builder
	for range 200 {
		b.WriteString("<p>" + strings.Repeat("role detail ", 8) + "</p>")
	}
	b.WriteString("<p>APPLY_TAIL_MARKER email us</p>")
	segs := segmentDocument(b.String())
	out, sent := numberSegments(segs, 1000)
	if !strings.Contains(out, "APPLY_TAIL_MARKER") || !strings.Contains(out, "[...]") {
		t.Fatalf("tail or marker lost: %q", out)
	}
	if utf8Len(out) > 1400 {
		t.Fatalf("sent %d runes, over budget", utf8Len(out))
	}
	if !sent[segmentNumberIn(segs, "role detail")] {
		t.Fatal("head not sent")
	}
}

func segmentNumberIn(segs []segment, needle string) int {
	for i, s := range segs {
		if strings.Contains(s.text, needle) {
			return i
		}
	}
	return -1
}

func utf8Len(s string) int { return utf8.RuneCountInString(s) }

func itoaList(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, ",")
}

// Picking one item of a list keeps both lists well formed, and a container
// whose text all went keeps no stray tags.
func TestSplitSegments_KeepsMarkupBalanced(t *testing.T) {
	doc := `<div><p>Build payment systems for customers.</p><ul><li>Go and Postgres</li><li>Email cv@acme.test to apply</li></ul></div>`
	segs := segmentDocument(doc)
	picked := map[int]bool{segmentNumberIn(segs, "Email cv"): true}
	clean, how := splitSegments(segs, picked)
	if clean != `<div><p>Build payment systems for customers.</p><ul><li>Go and Postgres</li></ul></div>` {
		t.Fatalf("clean=%q", clean)
	}
	if how != `<ul><li>Email cv@acme.test to apply</li></ul>` {
		t.Fatalf("how=%q", how)
	}

	doc = `<div>Apply at acme.test/jobs</div><p>Role details stay public here.</p>`
	segs = segmentDocument(doc)
	clean, how = splitSegments(segs, map[int]bool{segmentNumberIn(segs, "Apply at"): true})
	if clean != `<p>Role details stay public here.</p>` || how != `<div>Apply at acme.test/jobs</div>` {
		t.Fatalf("clean=%q how=%q", clean, how)
	}
}

// Markdown and plain text are never re-rendered as HTML (entities and
// ampersands stay as they were).
func TestSplitSegments_MarkdownUntouched(t *testing.T) {
	doc := "Q&A team builds R&D tools.\n\nEmail a&b@acme.test to apply.\n"
	segs := segmentDocument(doc)
	clean, how := splitSegments(segs, map[int]bool{segmentNumberIn(segs, "Email"): true})
	if clean != "Q&A team builds R&D tools." || how != "Email a&b@acme.test to apply." {
		t.Fatalf("clean=%q how=%q", clean, how)
	}
}
