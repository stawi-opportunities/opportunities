package redact

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nyaruka/phonenumbers"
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
		{name: "US no plus", in: "Text us: 1 (415) 555-2671 or 14155552671", gone: []string{"555-2671", "14155552671"}},
		{name: "US no plus bare", in: "14155552671", gone: []string{"14155552671"}},
		{name: "US no plus dashed", in: "Ask for Ann, 1-415-555-2671", gone: []string{"555-2671"}},
		{name: "US national", in: "Ask for Ann (415) 555-2671", gone: []string{"555-2671"}, kept: []string{"Ask for Ann"}},
		{name: "US national dashed", in: "Ann 415-555-2671.", gone: []string{"555-2671"}},
		{name: "US national dotted", in: "Ann 415.555.2671", gone: []string{"555.2671"}},
		{name: "UK no plus", in: "Ann 442079460958", gone: []string{"442079460958"}},
		{name: "UK mobile no plus spaced", in: "Ann 44 7911 123456 any time", gone: []string{"7911"}, kept: []string{"any time"}},
		{name: "UK trunk zero", in: "Ann 44 (0)20 7946 0958", gone: []string{"7946"}},
		{name: "UK national", in: "Ann 07911 123456", gone: []string{"07911"}},
		{name: "India no plus", in: "HR 919876543210", gone: []string{"919876543210"}},
		{name: "India no plus spaced", in: "HR 91 98765 43210", gone: []string{"98765"}},
		{name: "India no plus dashed", in: "HR 91-98765-43210", gone: []string{"98765"}},
		{name: "India national after phone word", in: "Mob: 98765 43210", gone: []string{"98765"}},
		{name: "Brazil no plus", in: "RH 5511912345678", gone: []string{"5511912345678"}},
		{name: "Brazil no plus spaced", in: "RH 55 11 91234-5678", gone: []string{"91234"}},
		{name: "Brazil national", in: "RH (11) 91234-5678", gone: []string{"91234"}},
		{name: "Brazil national no parentheses", in: "RH 11 91234-5678", gone: []string{"91234"}},
		{name: "Brazil phone word", in: "Ligue 11 912345678", gone: []string{"912345678"}},
		{name: "Germany no plus", in: "Frau Roth 4915112345678", gone: []string{"4915112345678"}},
		{name: "Germany no plus trunk zero", in: "Frau Roth 49 (0)151 12345678", gone: []string{"12345678"}},
		{name: "Germany landline", in: "Frau Roth 49 30 1234567", gone: []string{"1234567"}},
		{name: "Philippines no plus", in: "Ana 639171234567", gone: []string{"639171234567"}},
		{name: "Philippines no plus spaced", in: "Ana 63 917 123 4567", gone: []string{"917 123"}},
		{name: "Philippines national", in: "Ana 0917 123 4567", gone: []string{"0917"}},
		{name: "Kenya no plus bare", in: "Mary 254722123456", gone: []string{"254722123456"}},
		{name: "Kenya no plus trunk zero", in: "Mary 254 0722 123 456", gone: []string{"0722"}},
		{name: "Mexico with the old mobile 1", in: "Luz 5215512345678", gone: []string{"5215512345678"}},
		{name: "Argentina", in: "Luz 5491123456789", gone: []string{"5491123456789"}},
		{name: "Saudi Arabia", in: "Omar 966501234567", gone: []string{"966501234567"}},
		{name: "China", in: "Li 8613812345678", gone: []string{"8613812345678"}},
		{name: "Singapore grouped", in: "Tan 65 9123 4567", gone: []string{"9123"}},
		{name: "two numbers side by side", in: "Ann 447911123456 919876543210", gone: []string{"447911123456", "919876543210"}},
		{name: "number then a year", in: "Ann 44 7911 123456 2026", gone: []string{"7911"}},
		{name: "job word then a number", in: "For this job 447911123456", gone: []string{"447911123456"}},
		{name: "no-break spaces as entities", in: "Ann 44&nbsp;7911&nbsp;123456", gone: []string{"7911"}},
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
		{name: "job id, eleven digits", in: "Job ID: 14155552671"},
		{name: "job id, ten digits", in: "Posting 3812345678 on their site"},
		{name: "requisition number", in: "Requisition No. 447911123456"},
		{name: "reference like an Indian number", in: "Ref 919876543210 applies"},
		{name: "hash id", in: "Opening #639171234567"},
		{name: "dashed reference like a US number", in: "Reference: 415-555-2671"},
		{name: "unassigned calling code", in: "Record 210123456789"},
		{name: "no such number in the US", in: "Batch 10155552671"},
		{name: "epoch seconds", in: "Updated 1766172000"},
		{name: "epoch milliseconds", in: "Updated 1766172000000"},
		{name: "ISBN", in: "ISBN 9780306406157"},
		{name: "US salary range", in: "Pay $75 000 - 95 000 a year"},
		{name: "Norwegian salary range", in: "Lønn 47 500 - 52 000 per måned"},
		{name: "German salary range", in: "Gehalt 45.500 - 52.800 brutto"},
		{name: "Indian salary", in: "INR 1200000 - 1800000 a year"},
		{name: "Indian salary in words", in: "₹ 12,00,000 - 18,00,000"},
		{name: "Philippine salary", in: "PHP 25 000 - 30 000 monthly"},
		{name: "round millions", in: "Turnover of 1 500 000 000 a year"},
		{name: "amount after a code", in: "Contract value EUR 49 301 234 567"},
		{name: "amount after a sign", in: "Budget: € 49 301 234 567"},
		{name: "date and hour", in: "Closes 2026-12-31 17"},
		{name: "two dates", in: "From 01.02.2026 - 28.02.2026"},
		{name: "day first date and year", in: "31 12 2026 2027"},
		{name: "years and counts", in: "Founded 1998 2004 2019"},
		{name: "opening hours", in: "Open 8 12 13 17 30 daily"},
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

// Every country's mobile numbers are masked when written with the calling
// code and no "+", in one piece or in groups.
func TestContacts_EveryCallingCode(t *testing.T) {
	regions := phonenumbers.GetSupportedRegions()
	if len(regions) < 200 {
		t.Fatalf("only %d regions", len(regions))
	}
	checked := 0
	for region := range regions {
		num := phonenumbers.GetExampleNumberForType(region, phonenumbers.MOBILE)
		if num == nil {
			continue
		}
		cc := strconv.Itoa(int(num.GetCountryCode()))
		national := phonenumbers.GetNationalSignificantNumber(num)
		var forms []string
		if n := len(cc + national); n >= 11 {
			forms = append(forms, "Ann "+cc+national)
		}
		if n := len(cc + national); n >= 9 {
			forms = append(forms, "Ann "+cc+" "+national, "Call "+cc+national)
		}
		for _, in := range forms {
			if checked++; strings.Contains(Contacts(in), national) {
				t.Errorf("%s: Contacts(%q) = %q", region, in, Contacts(in))
			}
		}
	}
	if checked < 600 {
		t.Errorf("only %d numbers checked", checked)
	}
}
