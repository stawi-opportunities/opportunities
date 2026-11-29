package jobqueue

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestPlanPeel(t *testing.T) {
	const (
		full    = "<p>Build and run the platform services for our customers.</p><p>To apply, email jobs@example.test.</p>"
		edited  = "<p>Build and run the platform services, now fully remote.</p><p>To apply, email hr@example.test.</p>"
		public  = "<p>Build and run the platform services for our customers.</p>"
		howText = "To apply, email jobs@example.test."
	)
	peeled := peelPrior{Exists: true, Description: public, HowToApply: howText, Mark: PeelOK, SourceHash: "h1", HasSource: true}
	held := peelPrior{Exists: true, Description: HeldPlaceholder, Raw: full, Mark: PeelPending, SourceHash: "h1", HasSource: true}
	legacy := peelPrior{Exists: true, Description: full, SourceHash: "h1", HasSource: true}

	tests := []struct {
		name     string
		mode     UnpeeledMode
		prior    peelPrior
		desc     string
		how      string
		hash     string
		wantOK   bool
		want     peelPlan
		wantDesc func(string) bool
	}{
		{name: "new listing is held", mode: UnpeeledHold, desc: full, hash: "h1", wantOK: true,
			want: peelPlan{Description: HeldPlaceholder, Raw: full, Mark: PeelPending, ResetFailures: true}},
		{name: "new listing in publish mode merges as before", mode: UnpeeledPublish, desc: full, hash: "h1"},
		{name: "new listing in excerpt mode shows an opening", mode: UnpeeledExcerpt, desc: full, hash: "h1", wantOK: true,
			wantDesc: func(d string) bool { return strings.HasPrefix(d, "<p>Build and run the platform services") }},
		{name: "new listing that arrives peeled merges as before", mode: UnpeeledHold, desc: public, how: howText, hash: "h1"},

		{name: "peeled, recrawl unchanged keeps the peeled description", mode: UnpeeledHold, prior: peeled, desc: full, hash: "h1", wantOK: true,
			want: peelPlan{Description: public, Mark: PeelOK}},
		{name: "peeled, recrawl from a new source keeps the peeled description", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: public, HowToApply: howText, Mark: PeelOK}, desc: edited, hash: "h9", wantOK: true,
			want: peelPlan{Description: public, Mark: PeelOK}},
		{name: "peeled, source edited: keep public, store raw, mark stale", mode: UnpeeledHold, prior: peeled, desc: edited, hash: "h2", wantOK: true,
			want: peelPlan{Description: public, Raw: edited, Mark: PeelStale, ResetFailures: true}},
		// The content hash moved for another field but the text is the one
		// already peeled: no re-peel, in either mode.
		{name: "peeled, hash moved but same text: peel result stands", mode: UnpeeledHold,
			prior: withPeeledFrom(peeled, full), desc: full, hash: "h2", wantOK: true,
			want: peelPlan{Description: public, Mark: PeelOK}},
		{name: "peeled, hash moved but same text in publish mode: peel result stands", mode: UnpeeledPublish,
			prior: withPeeledFrom(peeled, "  "+full+"\n"), desc: full, hash: "h2", wantOK: true,
			want: peelPlan{Description: public, Mark: PeelOK}},
		{name: "peeled, text really edited: re-peel despite a fingerprint", mode: UnpeeledHold,
			prior: withPeeledFrom(peeled, full), desc: edited, hash: "h2", wantOK: true,
			want: peelPlan{Description: public, Raw: edited, Mark: PeelStale, ResetFailures: true}},
		{name: "stale, edit reverted to the peeled text: still waits for the re-peel", mode: UnpeeledHold,
			prior: withPeeledFrom(peelPrior{Exists: true, Description: public, HowToApply: howText, Raw: edited, Mark: PeelStale, SourceHash: "h2", HasSource: true}, full),
			desc:  full, hash: "h3", wantOK: true,
			want: peelPlan{Description: public, Raw: full, Mark: PeelStale, ResetFailures: true}},
		{name: "peeled none, source edited: re-peel", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: full, Mark: PeelNone, SourceHash: "h1", HasSource: true}, desc: edited, hash: "h2", wantOK: true,
			want: peelPlan{Description: full, Raw: edited, Mark: PeelStale, ResetFailures: true}},
		{name: "stale, edited again: newest raw waits", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: public, HowToApply: howText, Raw: edited, Mark: PeelStale, SourceHash: "h2", HasSource: true},
			desc:  full, hash: "h3", wantOK: true,
			want: peelPlan{Description: public, Raw: full, Mark: PeelStale, ResetFailures: true}},
		{name: "peeled, edited, publish mode shows the new text but still re-peels", mode: UnpeeledPublish, prior: peeled, desc: edited, hash: "h2", wantOK: true,
			want: peelPlan{Description: edited, Raw: edited, Mark: PeelStale, ResetFailures: true}},
		{name: "stale row receives a peeled listing", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: public, HowToApply: howText, Raw: edited, Mark: PeelStale}, desc: public, how: "Apply online.", wantOK: true,
			want: peelPlan{Description: public, Mark: PeelOK, ResetFailures: true}},

		{name: "held, recrawl unchanged stays held", mode: UnpeeledHold, prior: held, desc: full, hash: "h1", wantOK: true,
			want: peelPlan{Description: HeldPlaceholder, Raw: full, Mark: PeelPending}},
		{name: "held, edited: newest raw waits", mode: UnpeeledHold, prior: held, desc: edited, hash: "h2", wantOK: true,
			want: peelPlan{Description: HeldPlaceholder, Raw: edited, Mark: PeelPending, ResetFailures: true}},
		{name: "held and given up, edited: retried", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: HeldPlaceholder, Raw: full, Mark: PeelFailed, SourceHash: "h1", HasSource: true}, desc: edited, hash: "h2", wantOK: true,
			want: peelPlan{Description: HeldPlaceholder, Raw: edited, Mark: PeelPending, ResetFailures: true}},
		{name: "held and given up, unchanged: stays failed", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: HeldPlaceholder, Raw: full, Mark: PeelFailed, SourceHash: "h1", HasSource: true}, desc: full, hash: "h1", wantOK: true,
			want: peelPlan{Description: ExcerptHTML(full), Raw: full, Mark: PeelFailed}},
		{name: "given up, publish mode publishes the raw text", mode: UnpeeledPublish,
			prior: peelPrior{Exists: true, Description: HeldPlaceholder, Raw: full, Mark: PeelFailed, SourceHash: "h1", HasSource: true}, desc: full, hash: "h1", wantOK: true,
			want: peelPlan{Description: full, Raw: full, Mark: PeelFailed}},
		{name: "held row receives a peeled listing", mode: UnpeeledHold, prior: held, desc: public, how: howText, wantOK: true,
			want: peelPlan{Description: public, Mark: PeelOK, ResetFailures: true}},

		{name: "new short listing is published: too short to peel", mode: UnpeeledHold, desc: "<p>Short.</p>", hash: "h1"},
		{name: "held row edited to a short text is published", mode: UnpeeledHold, prior: held, desc: "<p>Short.</p>", hash: "h2", wantOK: true,
			want: peelPlan{Description: "<p>Short.</p>", ResetFailures: true}},
		{name: "peeled row edited to a short text is published", mode: UnpeeledHold, prior: peeled, desc: "<p>Short.</p>", hash: "h2", wantOK: true,
			want: peelPlan{Description: "<p>Short.</p>", Mark: PeelNone, ResetFailures: true}},
		{name: "peeled row, unchanged short recrawl keeps the peeled description", mode: UnpeeledHold, prior: peeled, desc: "<p>Short.</p>", hash: "h1", wantOK: true,
			want: peelPlan{Description: public, Mark: PeelOK}},
		// Rollout hazard: an older backfill peeled the placeholder itself
		// and marked the row none/ok while the raw text still waits.
		{name: "raw text with mark none is still held", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: HeldPlaceholder, Raw: full, Mark: PeelNone, SourceHash: "h1", HasSource: true}, desc: full, hash: "h1", wantOK: true,
			want: peelPlan{Description: HeldPlaceholder, Raw: full, Mark: PeelPending}},
		{name: "raw text with mark ok is still held", mode: UnpeeledHold,
			prior: peelPrior{Exists: true, Description: HeldPlaceholder, Raw: full, Mark: PeelOK, SourceHash: "h1", HasSource: true}, desc: edited, hash: "h2", wantOK: true,
			want: peelPlan{Description: HeldPlaceholder, Raw: edited, Mark: PeelPending, ResetFailures: true}},
		{name: "legacy unpeeled public row is held on recrawl", mode: UnpeeledHold, prior: legacy, desc: full, hash: "h1", wantOK: true,
			want: peelPlan{Description: HeldPlaceholder, Raw: full, Mark: PeelPending, ResetFailures: true}},
		{name: "legacy unpeeled row in publish mode merges as before", mode: UnpeeledPublish, prior: legacy, desc: full, hash: "h1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := planPeel(tc.mode, tc.prior, tc.desc, tc.how, tc.hash)
			if ok != tc.wantOK {
				t.Fatalf("override = %v, want %v (plan %+v)", ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if tc.wantDesc != nil {
				if !tc.wantDesc(got.Description) || got.Raw != tc.desc || got.Mark != PeelPending {
					t.Fatalf("plan = %+v", got)
				}
				if strings.Contains(got.Description, "<p>To apply") {
					t.Fatalf("excerpt kept markup: %q", got.Description)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("plan = %+v\nwant   %+v", got, tc.want)
			}
		})
	}
}

func TestParseUnpeeledMode(t *testing.T) {
	for in, want := range map[string]UnpeeledMode{"": UnpeeledHold, "hold": UnpeeledHold, " Excerpt ": UnpeeledExcerpt, "publish": UnpeeledPublish} {
		got, err := ParseUnpeeledMode(in)
		if err != nil || got != want {
			t.Fatalf("ParseUnpeeledMode(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseUnpeeledMode("show"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestExcerpt(t *testing.T) {
	long := "<p>" + strings.Repeat("word ", 200) + "</p>"
	got := excerpt(long, 50)
	if utf8.RuneCountInString(got) > 51 || !strings.HasSuffix(got, "…") || strings.Contains(got, "<") {
		t.Fatalf("excerpt = %q", got)
	}
	if got := excerpt("<p>Short &amp; sweet.</p>", 50); got != "Short & sweet." {
		t.Fatalf("excerpt = %q", got)
	}
}

// The placeholder must stay clearly under the peel minimum, so no backfill
// (including an older build still running during rollout) treats it as text
// worth peeling.
func TestHeldPlaceholderIsTooShortToPeel(t *testing.T) {
	if n := utf8.RuneCountInString(HeldPlaceholder); n >= MinPeelRunes/2 {
		t.Fatalf("placeholder is %d runes; keep it under %d", n, MinPeelRunes/2)
	}
}

func TestExcerptHTML(t *testing.T) {
	if got := ExcerptHTML("<p>Build &amp; run.</p>"); got != "<p>Build &amp; run.</p>" {
		t.Fatalf("ExcerptHTML = %q", got)
	}
	if got := ExcerptHTML("<p> </p>"); got != HeldPlaceholder {
		t.Fatalf("empty text falls back to the placeholder, got %q", got)
	}
}

// PeelSpaceChars is the White_Space set strings.TrimSpace uses, spelled out
// so SQL (btrim with this set) and Go measure text the same way.
func TestPeelSpaceCharsMatchesUnicodeSpace(t *testing.T) {
	for r := rune(0); r <= 0x3000; r++ {
		if unicode.IsSpace(r) != strings.ContainsRune(PeelSpaceChars, r) {
			t.Fatalf("U+%04X: IsSpace=%v, in PeelSpaceChars=%v", r, unicode.IsSpace(r), !unicode.IsSpace(r))
		}
	}
	if got := PeelTextLen(" \n\t abc　\r\n"); got != 3 {
		t.Fatalf("PeelTextLen = %d", got)
	}
}

func withPeeledFrom(p peelPrior, text string) peelPrior {
	p.PeeledFrom = PeelSourceFingerprint(text)
	return p
}

func TestPeelSourceFingerprint(t *testing.T) {
	if PeelSourceFingerprint(" a\n") != PeelSourceFingerprint("a") {
		t.Fatal("fingerprint must ignore the whitespace TrimPeelText trims")
	}
	if PeelSourceFingerprint("a") == PeelSourceFingerprint("b") || len(PeelSourceFingerprint("a")) != len(PeelAlgoVersion)+1+32 {
		t.Fatal("fingerprint must tell texts apart")
	}
}

// A fingerprint made by another algorithm version never equals the current
// one: a recrawl of text peeled by an older algorithm is queued for a
// re-peel, while the current version's fingerprint still skips it.
func TestPeelSourceFingerprint_CarriesAlgorithmVersion(t *testing.T) {
	const text = "<p>Build and run the platform services for our customers every single day of the week.</p>"
	fp := PeelSourceFingerprint(text)
	if !strings.HasPrefix(fp, PeelAlgoVersion+":") {
		t.Fatalf("fingerprint %q lacks version prefix %q", fp, PeelAlgoVersion)
	}
	prior := peelPrior{Exists: true, Description: "<p>public</p>", Mark: PeelNone, SourceHash: "h1", HasSource: true}
	for name, tc := range map[string]struct {
		peeledFrom string
		wantMark   string
	}{
		"current version, other fields changed": {fp, PeelNone},
		"previous version of the same text":     {strings.TrimPrefix(fp, PeelAlgoVersion+":"), PeelStale},
		"older numbered version":                {"v1:" + strings.TrimPrefix(fp, PeelAlgoVersion+":"), PeelStale},
	} {
		p := prior
		p.PeeledFrom = tc.peeledFrom
		plan, ok := planPeel(UnpeeledHold, p, text, "", "h2")
		if !ok || plan.Mark != tc.wantMark {
			t.Errorf("%s: plan=%+v ok=%v, want mark %q", name, plan, ok, tc.wantMark)
		}
	}
}
