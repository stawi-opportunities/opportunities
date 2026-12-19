package phonenumber

import (
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/nyaruka/phonenumbers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		raw, country, want string
	}{
		{"0712 345 678", "KE", "+254712345678"},
		{"(+254) 712 345678", "", "+254712345678"},
		{"( +254 ) 712 345678", "UG", "+254712345678"},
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
		{"919876543210", "IN", "+919876543210"},
		{"4915123456789", "DE", "+4915123456789"},
		// A Kenyan's number is not read in another country unless it is one
		// there too and they said the phone is from there.
		{"0712345678", "DE", "+49712345678"},
		{"0712345678", "GB", ""},
		{"0712345678", "AE", ""},
		{"0712345678", "US", ""},
		{"254712345678", "DE", "+254712345678"},
		{"254712345678", "AT", "+254712345678"},
		{"254712345678", "IN", "+254712345678"},
		{"254712345678", "CN", "+254712345678"},
		{"254712345678", "ID", "+254712345678"},
		{"0772123456", "GB", ""},
		{"256772123456", "DE", "+256772123456"},
		{"0241234567", "US", ""},
		{"233241234567", "DE", "+233241234567"},
		{"08031234567", "AE", ""},
		{"2348031234567", "AT", "+2348031234567"},
		{"6591234567", "KE", "+6591234567"},
		// Bare digits that are one number at home and another abroad: the
		// phone's country decides, and without it they stay as typed.
		{"479 555 0123", "", ""},
		{"(479) 555-0123", "", ""},
		{"166 7859 0784", "", ""},
		{"51 99123-4567", "", ""},
		{"369 654 6369", "", ""},
		{"4791234567", "", ""},
		{"6591234567", "", ""},
		{"254712345678", "", ""},
		{"479 555 0123", "US", "+14795550123"},
		{"(479) 555-0123", "US", "+14795550123"},
		{"166 7859 0784", "CN", "+8616678590784"},
		{"51 99123-4567", "BR", "+5551991234567"},
		{"369 654 6369", "IT", "+393696546369"},
		// Brackets hold an area code, so the number is never one abroad.
		{"(479) 555-0123", "KE", ""},
		{"4795550123", "KE", "+4795550123"},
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

// Random mobiles of each country, written without any country code, are read
// as that country's when it is given and never guessed when it is not.
func TestNormalize_LocalMobilesStayHome(t *testing.T) {
	const perCountry = 400
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a repeatable sample
	for _, cc := range []string{
		"AE", "AU", "BR", "CN", "CO", "DE", "ES", "FR", "GB", "GH", "ID", "IN", "IT", "JP", "KE", "MX", "NG", "PE", "PH", "PK",
		"PL", "TZ", "UG", "US", "VN", "ZA",
	} {
		example := phonenumbers.GetExampleNumberForType(cc, phonenumbers.MOBILE)
		width := len(phonenumbers.GetNationalSignificantNumber(example))
		low := uint64(1)
		for range width - 1 {
			low *= 10
		}
		for found := 0; found < perCountry; {
			n := &phonenumbers.PhoneNumber{CountryCode: example.CountryCode}
			national := low + rnd.Uint64N(9*low)
			n.NationalNumber = &national
			if !phonenumbers.IsValidNumberForRegion(n, cc) || !isMobile(n) {
				continue
			}
			found++
			want := phonenumbers.Format(n, phonenumbers.E164)
			for _, raw := range []string{strconv.FormatUint(national, 10), phonenumbers.Format(n, phonenumbers.NATIONAL)} {
				got, ok := Normalize(raw, cc)
				require.True(t, ok, "%s: %q", cc, raw)
				require.Equal(t, want, got, "%s: %q", cc, raw)
				_, ok = Normalize(raw, "")
				require.False(t, ok, "%q without a country", raw)
			}
		}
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
		{"35500 45750", "IN", false},
		{"12.500.000", "ID", false},
		{"98765 43210, 98765 43211", "IN", true},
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
