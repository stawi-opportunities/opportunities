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
		// Month-year and date ranges.
		{"2019-01 - 2021-03", false},
		{"05.2018 – 06.2020", false},
		{"2019.01-2021.03", false},
		{"1999 - 2003 (4)", false},
		{"01/2019 - 03/2021", false},
		{"2021-05-01 - 2022-06-30", false},
		{"2019 2020 12", false},
		// Extensions are part of a valid number.
		{"+254 712 345 678 ext 12", true},
		{"+254 712 345 678 ext. 12", true},
		{"+1 415 555 2671 x204", true},
		{"+1 415 555 2671;ext=204", true},
		{"+1 (415) 555-2671 #204", true},
		// Not phone numbers at all.
		{"", false},
		{"   ", false},
		{"12345", false},
		{"1234567890123456", false},
		{"jane@example.com", false},
		{"+254 712 345 678 ext", false},
		{"2021-2026 x12", false},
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

func TestPhone_StripsExtension(t *testing.T) {
	cases := map[string]string{
		"+254 712 345 678 ext 12": "+254 712 345 678",
		"+1 415 555 2671;ext=204": "+1 415 555 2671",
		"+1 (415) 555-2671 #204":  "+1 (415) 555-2671",
		" +254712345678 ":         "+254712345678",
	}
	for in, want := range cases {
		got, ok := Phone(in)
		if !ok || got != want {
			t.Fatalf("Phone(%q) = %q, %v; want %q, true", in, got, ok, want)
		}
	}
	if got, ok := Phone("2019-01 - 2021-03"); ok || got != "" {
		t.Fatalf("Phone(date range) = %q, %v; want rejection", got, ok)
	}
}
