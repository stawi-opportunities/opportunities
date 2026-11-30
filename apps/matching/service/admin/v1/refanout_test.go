package v1

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClampRefanOut(t *testing.T) {
	for _, tc := range []struct {
		name      string
		batch     int
		rate      float64
		wantBatch int
		wantRate  float64
	}{
		{"defaults", 0, 0, 500, 50},
		{"fits", 500, 50, 500, 50},
		{"clamped to 25s of rate", 500, 10, 250, 10},
		{"slow rate floors at one", 500, 0.01, 1, 0.01},
		{"fast rate keeps batch", 500, 1000, 500, 1000},
	} {
		b, r := ClampRefanOut(tc.batch, tc.rate)
		require.Equal(t, tc.wantBatch, b, tc.name)
		require.InDelta(t, tc.wantRate, r, 1e-9, tc.name)
		if r*25 >= 1 {
			require.LessOrEqual(t, float64(b)/r, 25.0+1e-9, tc.name)
		}
	}
}
