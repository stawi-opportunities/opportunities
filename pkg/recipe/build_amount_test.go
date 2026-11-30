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
	} {
		require.InDelta(t, want, parseFloat(in), 1e-9, in)
	}
}
