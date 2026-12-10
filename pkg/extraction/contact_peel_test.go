package extraction

import (
	"strings"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/redact"
)

func TestDeterministicPeel(t *testing.T) {
	cases := []struct {
		name string
		in   string
		// public must keep keep and drop drop; how must hold inHow.
		keep, drop, inHow []string
	}{
		{
			name: "html apply heading section",
			in: "<p>We are hiring a cook for our Westlands restaurant.</p><h3>Requirements</h3><ul><li>3 years experience</li></ul>" +
				"<h3>How to apply</h3><p>Interested candidates should send their CV and certificates by 30 December.</p><p>Email: jobs@acme.co.ke</p>",
			keep:  []string{"hiring a cook", "3 years experience", "Requirements"},
			drop:  []string{"How to apply", "jobs@acme.co.ke", "Interested candidates", "certificates"},
			inHow: []string{"jobs@acme.co.ke", "Interested candidates"},
		},
		{
			name:  "send cv to line",
			in:    "Accountant needed in Lagos with ICAN certification and five years of practice.\nSend your CV to careers@firm.ng before Friday.\nSalary is competitive.",
			keep:  []string{"Accountant needed", "Salary is competitive"},
			drop:  []string{"careers@firm.ng", "Send your CV"},
			inHow: []string{"careers@firm.ng"},
		},
		{
			name:  "phone under apply heading",
			in:    "Security guard wanted for a residential estate in Kilimani, night shift, must be honest.\n\nTo apply:\n0722 123 456\n+254 733 654 321",
			keep:  []string{"Security guard wanted"},
			drop:  []string{"0722", "733 654", "To apply"},
			inHow: []string{"0722 123 456", "+254 733 654 321"},
		},
		{
			name:  "single paragraph informal ad",
			in:    "House help needed in Kilimani. Must cook, clean and care for two children. Live-in, Sundays off. Call or WhatsApp 0722 123 456 for interview.",
			keep:  []string{"House help needed in Kilimani", "Sundays off"},
			drop:  []string{"0722", "123 456"},
			inHow: []string{"0722 123 456"},
		},
		{
			name:  "swahili",
			in:    "Tunatafuta mfanyakazi wa shamba Nakuru, anayejua kufuga ng'ombe na kulima mahindi.\nTuma CV kwa 0712 345 678 au piga simu.",
			keep:  []string{"mfanyakazi wa shamba"},
			drop:  []string{"0712"},
			inHow: []string{"0712 345 678"},
		},
		{
			name:  "whatsapp link",
			in:    `<p>Watchman needed for a godown in Industrial Area, Nairobi, with own transport.</p><p><a href="https://wa.me/254712345678">Chat with us on WhatsApp</a></p>`,
			keep:  []string{"Watchman needed"},
			drop:  []string{"wa.me", "254712345678"},
			inHow: []string{"wa.me/254712345678"},
		},
		{
			name:  "contact inside a sentence the segment rules keep",
			in:    "Driver required for a logistics company in Accra with a valid licence class B and C. Our office line +233 24 123 4567 is open weekdays.\n\nDuties include deliveries and vehicle care across the region.",
			keep:  []string{"Driver required", "Duties include"},
			drop:  []string{"24 123 4567"},
			inHow: []string{"+233 24 123 4567"},
		},
		{
			name: "number split by markup",
			in:   "<p>Cook wanted for a busy hotel kitchen in Mombasa, experienced with Swahili dishes.</p><p>Call <b>0722</b> 123<br>456</p>",
			keep: []string{"Cook wanted"},
			// A number split by a line break spans two segments: neither
			// holds it whole, so it stays in place and the final mask hides
			// it (subscribers read it in the original text).
			drop: []string{"0722", "123"},
		},
		{
			name: "no instructions",
			in:   "<p>Farm worker needed in Eldoret for maize and dairy. Accommodation provided. Salary KES 12,000 per month.</p>",
			keep: []string{"Farm worker needed", "KES 12,000"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			public, how := DeterministicPeel(tc.in)
			for _, k := range tc.keep {
				if !strings.Contains(public, k) {
					t.Errorf("public lost %q:\n%s", k, public)
				}
			}
			for _, d := range tc.drop {
				if strings.Contains(public, d) {
					t.Errorf("public still has %q:\n%s", d, public)
				}
			}
			for _, h := range tc.inHow {
				if !strings.Contains(how, h) {
					t.Errorf("how to apply lacks %q:\n%s", h, how)
				}
			}
			if len(tc.inHow) == 0 && how != "" && !strings.Contains(tc.name, "markup") {
				t.Errorf("how to apply = %q, want none", how)
			}
			if redact.HasContact(public) {
				t.Errorf("public still holds a contact detail:\n%s", public)
			}
		})
	}
}

func TestDeterministicPeel_EverythingIsInstructions(t *testing.T) {
	public, how := DeterministicPeel("Send your CV to jobs@acme.com\nCall 0722 123 456")
	if public != "" {
		t.Fatalf("public = %q, want empty (the caller shows a placeholder)", public)
	}
	if !strings.Contains(how, "jobs@acme.com") || !strings.Contains(how, "0722 123 456") {
		t.Fatalf("how = %q, want both contacts", how)
	}
}

func TestDeterministicPeel_Empty(t *testing.T) {
	if p, h := DeterministicPeel("   "); p != "" || h != "" {
		t.Fatalf("DeterministicPeel(blank) = %q, %q", p, h)
	}
}

func TestPublicSnippetText(t *testing.T) {
	in := "<p>House help needed in Kilimani. Call 0722 123 456 now.</p><h3>How to apply</h3><p>Send CV to hr@acme.com</p>"
	got := PublicSnippetText(in, 280)
	if redact.HasContact(got) || strings.Contains(got, "How to apply") || strings.Contains(got, "0722") {
		t.Fatalf("snippet leaks: %q", got)
	}
	if !strings.Contains(got, "House help needed in Kilimani.") {
		t.Fatalf("snippet lost the description: %q", got)
	}
}

func TestPublicSnippetText_CutNeverSplitsAContact(t *testing.T) {
	// The source cut falls inside the number, and the instructions before
	// it are peeled away, so what is left of it would open the snippet.
	tail := "Cook needed, call 0722 123 456 today."
	cutAt := strings.Index(tail, "0722") + 6 // inside the number
	pad := strings.Repeat("Send your CV to the office. ", snippetSourceBytes/20)
	pad = pad[:snippetSourceBytes-cutAt-1] + " "
	in := pad + tail
	if got := PublicSnippetText(in, 280); strings.Contains(got, "0722") {
		t.Fatalf("snippet holds part of the number: %q", got)
	}
	// No line, tag or sentence end: the whole text is read and masked.
	long := strings.Repeat("word ", snippetSourceBytes/5) + "call 0722 123 456"
	if got := PublicSnippetText(long, 280); redact.HasContact(got) {
		t.Fatalf("snippet leaks: %q", got)
	}
}
