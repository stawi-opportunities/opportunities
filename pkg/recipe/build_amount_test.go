package recipe

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Extracted pay reads as boards write it; ParseFloat turned all of these
// into 0.
func TestParseFloat_BoardPayTexts(t *testing.T) {
	for in, want := range map[string]float64{
		"15,000": 15000, "Ksh 15,000/=": 15000, "15k": 15000, "1250.50": 1250.5, "": 0, "negotiable": 0,
		"Call 0712345678": 0, "KES 15,000 - 20,000": 15000,
	} {
		require.InDelta(t, want, parseFloat(in), 1e-9, in)
	}
	require.InDelta(t, 20000.0, parseMaxFloat("KES 15,000 - 20,000"), 1e-9, "a max field takes the upper end")
}
