package portfolio

import (
	"bytes"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// insertBeforeMarker returns b with junk inserted just before the first
// 0xFF<marker> segment.
func insertBeforeMarker(t *testing.T, b []byte, marker byte, junk []byte) []byte {
	t.Helper()
	i := bytes.Index(b, []byte{0xFF, marker})
	require.Positive(t, i, "marker %#x present", marker)
	out := append([]byte{}, b[:i]...)
	out = append(out, junk...)
	return append(out, b[i:]...)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return b
}

func TestJPEGProgressive(t *testing.T) {
	progressive := fixture(t, "progressive-6mp.jpg")
	baseline := fixture(t, "baseline-12mp.jpg")
	cases := []struct {
		name string
		body []byte
		want bool
	}{
		{"baseline", baseline, false},
		{"progressive", progressive, true},
		{"stray byte before SOF2", insertBeforeMarker(t, progressive, 0xC2, []byte{0x00}), true},
		{"stray bytes before SOF2", insertBeforeMarker(t, progressive, 0xC2, []byte{0x12, 0x34, 0x56}), true},
		{"fill bytes before SOF2", insertBeforeMarker(t, progressive, 0xC2, []byte{0xFF, 0xFF}), true},
		{"stray byte before SOF0", insertBeforeMarker(t, baseline, 0xC0, []byte{0x00}), false},
		{"not a JPEG", []byte("GIF89a"), true},
		{"truncated header", progressive[:20], true},
		{"zero segment length", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x00, 0xFF, 0xC0}, true},
		{"scan before any frame", []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, jpegProgressive(tc.body))
		})
	}
}

// A stray byte before SOF2 is skipped by image/jpeg, so the crafted file
// still decodes as progressive: it must get the heavy budget.
func TestProcessImage_CraftedProgressiveGetsTheHeavyBudget(t *testing.T) {
	crafted := insertBeforeMarker(t, fixture(t, "progressive-6mp.jpg"), 0xC2, []byte{0x00})
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(crafted))
	require.NoError(t, err, "the decoder accepts the stray byte")
	require.Equal(t, 6_000_000, cfg.Width*cfg.Height)

	lim := DefaultLimits
	lim.HeavyMaxPixels = 5_000_000
	_, err = lim.ProcessImage(crafted)
	require.ErrorIs(t, err, ErrTooLarge)
}
