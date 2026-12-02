package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParsePayRange_LocalPayTexts(t *testing.T) {
	tests := []struct {
		in     string
		lo, hi float64
		ok     bool
	}{
		{"15,000", 15000, 15000, true},
		{"15000", 15000, 15000, true},
		{"2000", 2000, 2000, true},
		{"15000000", 15_000_000, 15_000_000, true},
		{"Ksh 15,000 per month", 15000, 15000, true},
		{"Ksh. 15,000/=", 15000, 15000, true},
		{"mshahara 15,000", 15000, 15000, true},
		{"Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678", 15000, 15000, true},
		{"KES 20 000 per month", 20000, 20000, true},
		{"15k", 15000, 15000, true},
		{"1.5m", 1_500_000, 1_500_000, true},
		{"15,000 - 20,000", 15000, 20000, true},
		{"KES 15,000 - 20,000", 15000, 20000, true},
		{"1,250.50", 1250.5, 1250.5, true},
		{"1.250,50", 1250.5, 1250.5, true},
		{"1.250.000", 1_250_000, 1_250_000, true},
		{"1,5", 1.5, 1.5, true},
		{"Salary 15000, 3 months contract", 15000, 15000, true},
		{"$80-120k", 80000, 120000, true},
		{"KES 50 - 70K", 50000, 70000, true},
		{"50k-60k", 50000, 60000, true},
		{"KES 2 million", 2_000_000, 2_000_000, true},
		{"$1.5 million", 1_500_000, 1_500_000, true},
		{"UGX 1500000 per month", 1_500_000, 1_500_000, true},
		{"$2,000 - $3,000", 2000, 3000, true},
		{"KES 20,000 - KES 30,000 per month", 20000, 30000, true},
		{"Pay: between 20,000 and 30,000", 20000, 30000, true},
		{"between 20,000 and 30,000 customers", 0, 0, false},
		{"Salary between KES 20,000 and 30,000", 20000, 30000, true},
		{"KES 20,000 and 2 days off", 20000, 20000, true},
		{"Posted 2025, salary 30k", 30000, 30000, true},
		{"3-5 years exp, KES 30,000", 30000, 30000, true},
		// Not pay: phone numbers, years, durations, codes, ids, prose
		// without a currency or pay word.
		{"Salary: Negotiable. Call 0722 123456", 0, 0, false},
		{"Call 0712345678", 0, 0, false},
		{"0712345678", 0, 0, false},
		{"+254 712 345 678", 0, 0, false},
		{"WhatsApp 254712345678", 0, 0, false},
		{"Posted 2025", 0, 0, false},
		{"8-4-4 certificate", 0, 0, false},
		{"3-5 years experience", 0, 0, false},
		{"15 months", 0, 0, false},
		{"Ref 1234567", 0, 0, false},
		{"House help needed in Kileleshwa, 2 children", 0, 0, false},
		{"", 0, 0, false},
		{"negotiable", 0, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			lo, hi, ok := ParsePayRange(tc.in)
			require.Equal(t, tc.ok, ok)
			require.InDelta(t, tc.lo, lo, 1e-9, "lo")
			require.InDelta(t, tc.hi, hi, 1e-9, "hi")
			min, okMin := ParseAmount(tc.in)
			max, okMax := ParseMaxAmount(tc.in)
			require.Equal(t, tc.ok, okMin)
			require.Equal(t, tc.ok, okMax)
			require.InDelta(t, tc.lo, min, 1e-9, "ParseAmount is the lower end")
			require.InDelta(t, tc.hi, max, 1e-9, "ParseMaxAmount is the upper end")
		})
	}
}

func TestNormalizeCurrencyIn_ShillingByCountry(t *testing.T) {
	require.Equal(t, "KES", NormalizeCurrencyIn("Shs", "KE"))
	require.Equal(t, "UGX", NormalizeCurrencyIn("Shs.", "ug"))
	require.Equal(t, "TZS", NormalizeCurrencyIn("Sh", "TZ"))
	require.Equal(t, "", NormalizeCurrencyIn("Shs", "NG"), "no shilling there")
	require.Equal(t, "KES", NormalizeCurrencyIn("Ksh", "UG"), "a named currency wins over the country")
}

func TestNormalizeCurrency_EastAfricanNames(t *testing.T) {
	tests := map[string]string{
		"Ksh": "KES", "KShs.": "KES", "kes": "KES", "Tsh": "TZS", "TShs": "TZS", "USh": "UGX", "UShs": "UGX",
		"Frw": "RWF", "RWF": "RWF", "Birr": "ETB", "ETB": "ETB", "$": "USD", "US$": "USD", "usd": "USD",
		"": "", "shillings": "", "K$X": "", "Shs": "", "TBD": "",
	}
	for in, want := range tests {
		require.Equal(t, want, NormalizeCurrency(in), "currency %q", in)
	}
}
