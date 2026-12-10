package redact

import (
	"regexp"
	"strings"
	"testing"
)

// digitRun finds a run of 7+ digits with separators: what is left of a
// phone number a redaction missed.
var digitRun = regexp.MustCompile(`\d(?:[\s().\-]?\d){6,}`)

func TestContacts_RemovesContactDetails(t *testing.T) {
	cases := []struct {
		name string
		in   string
		// gone must not appear in the output.
		gone []string
		// kept must still appear.
		kept []string
	}{
		{name: "kenya international", in: "Call +254 712 345 678 today.", gone: []string{"712", "345 678"}, kept: []string{"Call", "today."}},
		{name: "kenya international with trunk zero", in: "Call +254 0722 123 456.", gone: []string{"0722", "123 456"}},
		{name: "kenya national spaced", in: "Call 0722 123 456 for details", gone: []string{"0722", "123 456"}, kept: []string{"for details"}},
		{name: "kenya national compact", in: "Tel: 0722123456", gone: []string{"0722123456"}},
		{name: "kenya national dashed", in: "phone 0722-123-456", gone: []string{"0722-123-456"}},
		{name: "kenya landline", in: "Office 020 2345678", gone: []string{"2345678"}},
		{name: "kenya no plus country code", in: "WhatsApp 254722123456 now", gone: []string{"254722123456"}},
		{name: "kenya bare subscriber after keyword", in: "call 722 123 456", gone: []string{"722 123 456"}},
		{name: "nigeria international", in: "Reach us on +234 803 123 4567.", gone: []string{"803 123 4567"}},
		{name: "nigeria national", in: "Call 0803 123 4567", gone: []string{"0803 123 4567"}},
		{name: "nigeria compact", in: "08031234567", gone: []string{"08031234567"}},
		{name: "south africa international", in: "Phone +27 82 123 4567", gone: []string{"82 123 4567"}},
		{name: "south africa national", in: "Phone 082 123 4567", gone: []string{"082 123 4567"}},
		{name: "ghana", in: "Call +233 24 123 4567", gone: []string{"24 123 4567"}},
		{name: "uganda", in: "Call +256 772 123456", gone: []string{"772 123456"}},
		{name: "tanzania", in: "Piga 0754 123 456", gone: []string{"0754 123 456"}},
		{name: "double zero international", in: "Call 00254 712 345678", gone: []string{"712 345678"}},
		{name: "parenthesised", in: "Call (+254) 712-345-678", gone: []string{"712-345-678"}},
		{name: "international uk", in: "Call +44 20 7946 0958", gone: []string{"7946 0958"}},
		{name: "us", in: "Call +1 (415) 555-2671", gone: []string{"555-2671"}},
		{name: "two numbers", in: "0722 123 456 / 0733 654 321", gone: []string{"0722", "0733"}},
		{name: "non-breaking spaces", in: "Call 0722 123 456", gone: []string{"0722"}},
		{name: "email", in: "Send your CV to jobs@acme.co.ke today", gone: []string{"jobs@acme.co.ke", "acme.co.ke"}, kept: []string{"today"}},
		{name: "email plus tag", in: "hr+kenya@acme.com", gone: []string{"hr+kenya", "acme.com"}},
		{name: "email bracket at", in: "jobs [at] acme [dot] com", gone: []string{"acme", "jobs"}},
		{name: "email paren at", in: "jobs(at)acme.com", gone: []string{"acme.com"}},
		{name: "email spelled out", in: "write to jobs at acme dot com please", gone: []string{"acme dot com"}, kept: []string{"please"}},
		{name: "email entity", in: "jobs&#64;acme.com", gone: []string{"acme.com"}},
		{name: "email fullwidth at", in: "jobs＠acme.com", gone: []string{"acme.com"}},
		{name: "mailto link", in: `<a href="mailto:jobs@acme.com">Email us</a>`, gone: []string{"jobs@acme.com", "mailto"}},
		{name: "tel link", in: `<a href="tel:+254712345678">Call</a>`, gone: []string{"254712345678", "tel:"}},
		{name: "wa.me link", in: "Chat https://wa.me/254712345678 now", gone: []string{"wa.me", "254712345678"}, kept: []string{"now"}},
		{name: "wa.me bare", in: "wa.me/254712345678", gone: []string{"wa.me"}},
		{name: "whatsapp api link", in: `<a href="https://api.whatsapp.com/send?phone=254712345678">WhatsApp</a>`, gone: []string{"api.whatsapp.com", "254712345678"}},
		{name: "whatsapp group link", in: "Join chat.whatsapp.com/AbCdEf123", gone: []string{"chat.whatsapp.com", "AbCdEf123"}},
		{name: "en dash separators", in: "Call 0722–123–456", gone: []string{"0722", "123–456"}},
		{name: "thin and narrow spaces", in: "Call +254\u2009722\u202f123\u2009456", gone: []string{"722"}},
		{name: "markup inside a number", in: "Call <b>0722</b> 123<br>456 now", gone: []string{"0722", "123"}, kept: []string{"now"}},
		{name: "markdown escaped email", in: `Email john\_doe@acme.com`, gone: []string{"john", "acme.com"}},
		{name: "kenya cc dashed with keyword", in: "call 254-722-123-456", gone: []string{"254-722"}},
		{name: "kenya cc spaced", in: "254 722 123 456", gone: []string{"722 123 456"}},
		{name: "kenya cc dashed", in: "254-722-123-456", gone: []string{"722-123"}},
		{name: "nigeria cc spaced", in: "234 803 123 4567", gone: []string{"803 123"}},
		{name: "long styled tag inside a number", in: `Call 0722 <span style="font-weight:bold;color:#123456;font-size:14px">123</span> 456`, gone: []string{"0722"}},
		{name: "slash separated list", in: "0722123456/0733456789", gone: []string{"0722123456", "0733456789"}},
		{name: "slash separated international", in: "+254712345678/+254733123456", gone: []string{"712345678", "733123456"}},
		{name: "dash prefix", in: "Mob-0722123456", gone: []string{"0722123456"}},
		{name: "glued keyword", in: "Tel0722123456", gone: []string{"0722123456"}},
		{name: "glued wa", in: "WA0722123456", gone: []string{"0722123456"}},
		{name: "slash keyword international", in: "WhatsApp/+254712345678", gone: []string{"254712345678"}},
		{name: "telegram link", in: "Message t.me/acmejobs", gone: []string{"t.me/acmejobs"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Contacts(tc.in)
			for _, g := range tc.gone {
				if strings.Contains(got, g) {
					t.Fatalf("Contacts(%q) = %q, still contains %q", tc.in, got, g)
				}
			}
			for _, k := range tc.kept {
				if !strings.Contains(got, k) {
					t.Fatalf("Contacts(%q) = %q, lost %q", tc.in, got, k)
				}
			}
			// A masked link target is dropped with its href; text keeps a
			// placeholder.
			if !strings.Contains(tc.in, "href") && !strings.Contains(got, ContactPlaceholder) {
				t.Fatalf("Contacts(%q) = %q, want the placeholder %q", tc.in, got, ContactPlaceholder)
			}
			if m := digitRun.FindString(got); m != "" {
				t.Fatalf("Contacts(%q) = %q, left a phone-like digit run %q", tc.in, got, m)
			}
		})
	}
}

func TestContacts_KeepsNonContactNumbers(t *testing.T) {
	cases := []struct{ name, in string }{
		{name: "salary range", in: "Salary KES 25,000 - 35,000 per month"},
		{name: "salary compact", in: "Pay 25000-35000 monthly"},
		{name: "naira salary", in: "₦150,000 monthly"},
		{name: "year range", in: "Experience 2019-2024 preferred"},
		{name: "date", in: "Deadline 2026-12-31"},
		{name: "slashed date", in: "Closing 31/12/2026"},
		{name: "reference number", in: "Ref: KNH/HR/2026/45"},
		{name: "plain count", in: "We have 1200 employees in 14 counties"},
		{name: "six digit salary range spaced", in: "Salary KES 250 000 - 300 000 gross"},
		{name: "six digit salary range compact", in: "Pay 250000-300000 per month"},
		{name: "six digit salary range", in: "TZS 200000-260000"},
		{name: "year triple", in: "Seasons 2019-2021-2022"},
		{name: "number in a url path", in: `<a href="https://acme.com/jobs/0123456789">Job</a>`},
		{name: "number in an image name", in: `<img src="/uploads/0123456789.png">`},
		{name: "reference id", in: "Ref REF0012345678 applies"},
		{name: "keyword inside a word", in: "Engineering 2018 2019 2020"},
		{name: "offering years", in: "offering 2018 2019 2020 bonuses"},
		{name: "plain text", in: "House help needed in Kilimani, must cook and clean."},
		{name: "url without contact", in: "Apply at https://careers.acme.com/jobs/12345"},
		{name: "html markup", in: "<p><strong>Duties</strong></p><ul><li>Cooking</li></ul>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Contacts(tc.in); got != tc.in {
				t.Fatalf("Contacts(%q) = %q, want it unchanged", tc.in, got)
			}
		})
	}
}

func TestHasContact(t *testing.T) {
	if !HasContact("call 0722 123 456") || !HasContact("jobs@acme.com") || !HasContact("wa.me/2547") {
		t.Fatal("HasContact missed a contact")
	}
	if HasContact("Salary KES 25,000 - 35,000") || HasContact("") {
		t.Fatal("HasContact flagged text without a contact")
	}
}

// FuzzContacts: whatever the text, nothing Contacts recognises survives it.
func FuzzContacts(f *testing.F) {
	for _, s := range []string{
		"Call 0722 123 456", "jobs [at] acme [dot] com", "+254 0722 123 456 / 0733 654 321",
		`<a href="mailto:a@b.co">x</a>`, "wa.me/254712345678", "0722&nbsp;123&nbsp;456", "Salary 25,000-35,000",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if got := Contacts(s); HasContact(got) {
			t.Fatalf("Contacts(%q) = %q still holds a contact", s, got)
		}
	})
}

func TestTrimTrailingNumber(t *testing.T) {
	cases := map[string]string{
		"Call 0722 123<br>":     "Call",
		"Call 0722 123":         "Call",
		"Salary 25,000. Cook":   "Salary 25,000. Cook",
		"Ends with a year 2024": "Ends with a year 2024",
		"":                      "",
	}
	for in, want := range cases {
		if got := TrimTrailingNumber(in); got != want {
			t.Errorf("TrimTrailingNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func BenchmarkContacts_ManyDigitRuns(b *testing.B) {
	s := strings.Repeat("Grade 1234567 pays 2345678 a year. ", 800)
	for b.Loop() {
		_ = Contacts(s)
	}
}
