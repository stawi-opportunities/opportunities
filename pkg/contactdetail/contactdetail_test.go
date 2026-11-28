package contactdetail

import "testing"

func TestIsPhone(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"+254 712 345 678", true},
		{"+254712345678", true},
		{"0712 345 678", true},
		{"(020) 7946 0958", true},
		{"+1 (415) 555-2671", true},
		{"00 44 20 7946 0958", true},
		{"254-712-345-678", true},
		{"712.345.678", true},
		// Year ranges and dates from CV timelines.
		{"2021-2026", false},
		{"2021 - 2026", false},
		{"2021–2026", false},
		{"2019/2021", false},
		{"2014 2018", false},
		{"1998-05", false},
		{"2021-05-01", false},
		{"01.05.2021", false},
		{"05/01/2021", false},
		{"2014-2018 2019", false},
		// Not phone numbers at all.
		{"", false},
		{"   ", false},
		{"12345", false},
		{"1234567890123456", false},
		{"jane@example.com", false},
		{"+254 712 345 678 ext", false},
		{"12+3456789", false},
		{"++254712345678", false},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := IsPhone(tc.in); got != tc.want {
				t.Fatalf("IsPhone(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestIsEmail(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"jane@example.com", true},
		{" Jane.Doe+cv@mail.example.co.ke ", true},
		{"jane@example", false},
		{"jane example.com", false},
		{"2021-2026", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := IsEmail(tc.in); got != tc.want {
				t.Fatalf("IsEmail(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
