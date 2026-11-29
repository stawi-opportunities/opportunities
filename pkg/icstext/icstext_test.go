package icstext

import "testing"

func TestEscape(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "Interview", "Interview"},
		{"specials", `a\b;c,d`, `a\\b\;c\,d`},
		{"lf", "a\nb", `a\nb`},
		{"crlf", "a\r\nb", `a\nb`},
		{"bare cr cannot inject a property", "x\rATTENDEE:mailto:evil@example.com", `x\nATTENDEE:mailto:evil@example.com`},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Escape(tc.in); got != tc.want {
				t.Fatalf("Escape(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
