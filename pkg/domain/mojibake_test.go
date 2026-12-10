package domain

import "testing"

func TestRepairMojibake(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		// RemoteOK, as served (Latin-1 then UTF-8): the audit's examples.
		{"en dash", "SGS â\u0080\u0093 the worldâ\u0080\u0099s leading testing company", "SGS – the world’s leading testing company"},
		{"no-break spaces", "testing,Â inspectionÂ and certification", "testing, inspection and certification"},
		{"apostrophe", "Weâ\u0080\u0099re hiring", "We’re hiring"},
		// The Windows-1252 form of the same accident.
		{"cp1252 apostrophe", "Weâ€™re hiring", "We’re hiring"},
		{"cp1252 quotes", "â€œQualityâ€\u009d first", "“Quality” first"},
		{"accented letters", "CafÃ© in SÃ£o Paulo, naÃ¯ve", "Café in São Paulo, naïve"},
		{"bullet", "â€¢ Python", "• Python"},
		{"broken twice", "CafÃƒÂ©", "Café"},
		// Correct text is left alone.
		{"correct accents", "Café in São Paulo, naïve, pâte, Âge", "Café in São Paulo, naïve, pâte, Âge"},
		{"correct punctuation", "We’re hiring – apply “now”", "We’re hiring – apply “now”"},
		{"capital A tilde then O", "SÃO PAULO", "SÃO PAULO"},
		{"ascii", "Backend Engineer", "Backend Engineer"},
		{"empty", "", ""},
		// A lead with too few continuation characters at the end.
		{"truncated", "price: 10 â€", "price: 10 â€"},
		// Correct and broken characters in one text: each correct one kept.
		{"mixed", "Café – Weâ€™re", "Café – We’re"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := RepairMojibake(c.in)
			if got != c.want {
				t.Fatalf("RepairMojibake(%q) = %q, want %q", c.in, got, c.want)
			}
			if again := RepairMojibake(got); again != got {
				t.Fatalf("not idempotent: %q then %q", got, again)
			}
			if HasMojibake(c.in) != (c.in != c.want) {
				t.Fatalf("HasMojibake(%q) = %v", c.in, HasMojibake(c.in))
			}
		})
	}
}
