package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/redact"
)

const leakyDescription = "<p>House help needed in Kilimani. Must cook and clean. Call 0722 123 456 or +254 733 654 321.</p>" +
	"<h3>How to apply</h3><p>Send your CV to jobs@acme.co.ke or WhatsApp https://wa.me/254712345678</p>"

var leakyFragments = []string{"0722", "733 654", "jobs@acme.co.ke", "wa.me", "254712345678", "How to apply", "Send your CV"}

func TestPublicDescription_NoContactsInAnyPeelState(t *testing.T) {
	cases := []struct {
		name string
		mark string
		has  bool
		// wantHas is has_how_to_apply on the public read.
		wantHas bool
		// keep must survive (the description itself).
		keep string
	}{
		{name: "no marker (published unpeeled)", mark: "", wantHas: true, keep: "House help needed in Kilimani."},
		{name: "pending", mark: jobqueue.PeelPending, wantHas: true, keep: "House help needed in Kilimani."},
		{name: "stale", mark: jobqueue.PeelStale, wantHas: true, keep: "House help needed in Kilimani."},
		{name: "failed", mark: jobqueue.PeelFailed, wantHas: true, keep: "House help needed in Kilimani."},
		{name: "unknown marker", mark: "something-new", wantHas: true, keep: "House help needed in Kilimani."},
		// A peeled row should hold no contact; if the model let one
		// through, the inline guard still masks it.
		{name: "ok", mark: jobqueue.PeelOK, has: true, wantHas: true, keep: "House help needed in Kilimani."},
		{name: "none", mark: jobqueue.PeelNone, wantHas: false, keep: "House help needed in Kilimani."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			j := job{Description: leakyDescription, HasHowToApply: tc.has, Attributes: map[string]any{}}
			if tc.mark != "" {
				j.Attributes[jobqueue.PeelMarkKey] = tc.mark
			}
			desc, has := publicDescription(j)
			snippet := publicSnippet(j)
			for _, out := range []string{desc, snippet} {
				if redact.HasContact(out) {
					t.Fatalf("public output holds a contact: %q", out)
				}
				if tc.mark != jobqueue.PeelOK && tc.mark != jobqueue.PeelNone {
					for _, f := range leakyFragments {
						if strings.Contains(out, f) {
							t.Fatalf("public output holds %q: %q", f, out)
						}
					}
				}
			}
			if !strings.Contains(desc, tc.keep) || !strings.Contains(snippet, tc.keep) {
				t.Fatalf("public output lost the description: desc=%q snippet=%q", desc, snippet)
			}
			if has != tc.wantHas {
				t.Fatalf("has_how_to_apply = %v, want %v", has, tc.wantHas)
			}
		})
	}
}

func TestPublicDescription_OnlyInstructionsShowsPlaceholder(t *testing.T) {
	j := job{Description: "Send your CV to jobs@acme.com\nCall 0722 123 456", Attributes: map[string]any{jobqueue.PeelMarkKey: jobqueue.PeelFailed}}
	desc, has := publicDescription(j)
	if desc != jobqueue.HeldPlaceholder || !has {
		t.Fatalf("publicDescription = %q, %v; want the placeholder and has_how_to_apply", desc, has)
	}
	if s := publicSnippet(j); redact.HasContact(s) {
		t.Fatalf("snippet leaks: %q", s)
	}
}

func TestToSearchResult_SnippetHasNoContacts(t *testing.T) {
	r := toSearchResult(job{Slug: "x", Description: leakyDescription}, nil)
	if redact.HasContact(r.Snippet) || strings.Contains(r.Snippet, "0722") {
		t.Fatalf("snippet leaks: %q", r.Snippet)
	}
}

func BenchmarkPublicSnippet(b *testing.B) {
	j := job{Description: strings.Repeat("<p>Duties include cooking, cleaning and laundry for a family of five in Kileleshwa.</p>", 40) + leakyDescription}
	for b.Loop() {
		_ = publicSnippet(j)
	}
}

func BenchmarkPublicDescription(b *testing.B) {
	j := job{Description: strings.Repeat("<p>Duties include cooking, cleaning and laundry for a family of five in Kileleshwa.</p>", 40) + leakyDescription}
	for b.Loop() {
		_, _ = publicDescription(j)
	}
}

func TestPublicDescriptionHTML_MasksWhatRenderingDecodes(t *testing.T) {
	// Double-escaped "@" and digits become readable only once rendered.
	j := job{Description: "<p>Write to jobs&amp;#64;acme.com today.</p>", Attributes: map[string]any{jobqueue.PeelMarkKey: jobqueue.PeelOK}}
	got, _ := publicDescriptionHTML(j)
	if strings.Contains(got, "acme.com") {
		t.Fatalf("rendered description leaks: %q", got)
	}
}

func TestBuildSnippet_CutsRunes(t *testing.T) {
	got := buildSnippet(strings.Repeat("é", 400))
	if !utf8.ValidString(got) {
		t.Fatalf("snippet is not valid UTF-8: %q", got)
	}
}

func TestPublicSnippet_PeeledCutNeverLeavesPartOfANumber(t *testing.T) {
	// Short, tag-heavy text: the cut after <br> would leave "0722 123".
	desc := "<p>Cook.<br>Call 0722 123<br>" + strings.Repeat("<i></i>", peeledSnippetSourceBytes/7) + "456</p>"
	j := job{Description: desc, Attributes: map[string]any{jobqueue.PeelMarkKey: jobqueue.PeelNone}}
	if got := publicSnippet(j); strings.Contains(got, "0722") {
		t.Fatalf("snippet holds part of the number: %q", got)
	}
}
