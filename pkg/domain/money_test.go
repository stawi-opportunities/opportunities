package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseAmount_LocalPayTexts(t *testing.T) {
	tests := []struct {
		in   string
		want float64
		ok   bool
	}{
		{"15,000", 15000, true},
		{"Ksh 15,000 per month", 15000, true},
		{"Ksh. 15,000/=", 15000, true},
		{"mshahara 15,000", 15000, true},
		{"KES 20 000 per month", 20000, true},
		{"15k", 15000, true},
		{"1.5m", 1_500_000, true},
		{"15,000 - 20,000", 15000, true},
		{"1,250.50", 1250.5, true},
		{"1.250,50", 1250.5, true},
		{"1.250.000", 1_250_000, true},
		{"1,5", 1.5, true},
		{"80000", 80000, true},
		{"15000 3 months contract", 15000, true},
		{"15 months", 15, true},
		{"$80-120k", 80000, true},
		{"KES 50 - 70K", 50000, true},
		{"50k-60k", 50000, true},
		{"KES 2 million", 2_000_000, true},
		{"$1.5 million", 1_500_000, true},
		{"200-100k", 200, true},
		{"", 0, false},
		{"negotiable", 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := ParseAmount(tc.in)
			require.Equal(t, tc.ok, ok)
			require.InDelta(t, tc.want, got, 1e-9)
		})
	}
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
