package phonenumber

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		raw, country, want string
	}{
		{"0712 345 678", "KE", "+254712345678"},
		{"712345678", "KE", "+254712345678"},
		{"254712345678", "KE", "+254712345678"},
		{"(415) 555-2671", "US", "+14155552671"},
		{"1 415 555 2671", "US", "+14155552671"},
		{"98765 43210", "IN", "+919876543210"},
		{"098765 43210", "IN", "+919876543210"},
		{"(11) 91234-5678", "BR", "+5511912345678"},
		{"0171 2345678", "DE", "+491712345678"},
		{"020 7946 0958", "GB", "+442079460958"},
		{"06 12 34 56 78", "fr", "+33612345678"},
		{"612 34 56 78", "ES", "+34612345678"},
		// International numbers read the same wherever the writer is.
		{"+49 171 2345678", "US", "+491712345678"},
		{"+44 (0)20 7946 0958", "", "+442079460958"},
		{"0049 171 2345678", "KE", "+491712345678"},
		{"919876543210", "", "+919876543210"},
		{"4915123456789", "", "+4915123456789"},
		// Not phone numbers, or no country to read them in.
		{"0712345678", "", ""},
		{"0712345678", "XX", ""},
		{"call me", "US", ""},
		{"12345", "IN", ""},
		{"+0712345678", "KE", ""},
		{"+1234567890123456", "US", ""},
		{"", "US", ""},
	}
	for _, tc := range cases {
		got, ok := Normalize(tc.raw, tc.country)
		assert.Equal(t, tc.want, got, "%q in %s", tc.raw, tc.country)
		assert.Equal(t, tc.want != "", ok, "%q in %s", tc.raw, tc.country)
	}
}

func TestCountry(t *testing.T) {
	for phone, want := range map[string]string{
		"+254712345678": "KE", "+14155552671": "US", "+16135550123": "CA", "+919876543210": "IN",
		"+5511912345678": "BR", "+491712345678": "DE", "+442079460958": "GB", "+4412345678": "GB",
		"+881612345678": "", "nonsense": "", "": "",
	} {
		assert.Equal(t, want, Country(phone), phone)
	}
}

func TestLooksLocal(t *testing.T) {
	cases := []struct {
		run, country string
		want         bool
	}{
		{"(415) 555-2671", "US", true},
		{"415.555.2671", "US", true},
		{"98765 43210", "IN", true},
		{"11 91234-5678", "BR", true},
		{"0171 2345678", "DE", true},
		{"06 12 34 56 78", "FR", true},
		{"612 345 678", "ES", true},
		{"65000-80000", "IN", false},
		{"65,000 - 80,000", "IN", false},
		{"9,87,650", "IN", false},
		{"850.000 - 950.000", "ID", false},
		{"12.500 - 15.750", "BR", false},
		{"2026-12-05", "DK", false},
		{"2024 - 2026", "DK", false},
		{"15000-20000", "US", false},
		{"(415) 555-2671", "", false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, LooksLocal(tc.run, tc.country), "%q in %s", tc.run, tc.country)
	}
}
