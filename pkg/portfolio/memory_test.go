package portfolio_test

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
)

// maxDecodeBytes is the memory one photo upload may use. Matching processes
// one photo at a time, so this bounds the upload path's share of the pod.
const maxDecodeBytes = 150 << 20

// TestProcessImage_PeakMemory processes real fixtures at each budget's limit
// (written by Pillow: baseline JPEG and RGBA PNG at 12 MP; CMYK JPEG,
// progressive JPEG and 16-bit PNG at 6 MP) with the garbage collector off,
// so the bytes allocated are an upper bound on the peak heap.
func TestProcessImage_PeakMemory(t *testing.T) {
	cases := []struct{ file string }{
		{"baseline-12mp.jpg"}, {"rgba-12mp.png"},
		{"cmyk-6mp.jpg"}, {"progressive-6mp.jpg"}, {"gray16-6mp.png"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("testdata", tc.file))
			require.NoError(t, err)

			old := debug.SetGCPercent(-1)
			defer debug.SetGCPercent(old)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			p, err := portfolio.DefaultLimits.ProcessImage(body)
			runtime.ReadMemStats(&after)
			require.NoError(t, err, "a photo at its budget is accepted")
			require.LessOrEqual(t, p.Width, portfolio.DefaultLimits.FullLongSide)

			used := after.TotalAlloc - before.TotalAlloc
			t.Logf("%s: %d MB allocated", tc.file, used>>20)
			require.Less(t, used, uint64(maxDecodeBytes), "decode memory over budget")
		})
	}
}

// Heavy kinds get the smaller budget: the same fixtures are refused when the
// heavy budget is below their size, while the normal budget would allow them.
func TestProcessImage_HeavyKindsHaveTheSmallerBudget(t *testing.T) {
	lim := portfolio.DefaultLimits
	lim.HeavyMaxPixels = 5_000_000
	for _, f := range []string{"cmyk-6mp.jpg", "progressive-6mp.jpg", "gray16-6mp.png"} {
		body, err := os.ReadFile(filepath.Join("testdata", f))
		require.NoError(t, err)
		_, err = lim.ProcessImage(body)
		require.ErrorIs(t, err, portfolio.ErrTooLarge, f)
	}
	body, err := os.ReadFile(filepath.Join("testdata", "baseline-12mp.jpg"))
	require.NoError(t, err)
	_, err = lim.ProcessImage(body)
	require.NoError(t, err, "a baseline JPEG keeps the normal budget")
}
