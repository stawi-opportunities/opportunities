package portfolio_test

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
)

func TestJPEGOrientation_ReadsTheExifTag(t *testing.T) {
	jpg := encodeJPEG(t, testPicture(80, 60))
	for o := uint16(1); o <= 8; o++ {
		require.Equal(t, int(o), portfolio.JPEGOrientation(withExif(jpg, o)), "orientation %d", o)
	}
	require.Equal(t, 1, portfolio.JPEGOrientation(jpg), "no EXIF means upright")
	require.Equal(t, 1, portfolio.JPEGOrientation([]byte("not a jpeg")))
	require.Equal(t, 1, portfolio.JPEGOrientation(withExif(jpg, 42)), "out-of-range value is ignored")
}

func TestProcessImage_StripsExifAndGPS(t *testing.T) {
	src := withExif(encodeJPEG(t, testPicture(200, 120)), 1)
	require.True(t, bytes.Contains(src, []byte(gpsMarker)), "fixture carries the GPS marker")

	p, err := portfolio.DefaultLimits.ProcessImage(src)
	require.NoError(t, err)

	for name, out := range map[string][]byte{"full": p.Full, "thumb": p.Thumb} {
		require.False(t, bytes.Contains(out, []byte(gpsMarker)), "%s keeps GPS data", name)
		require.False(t, bytes.Contains(out, []byte("Exif\x00\x00")), "%s keeps an EXIF segment", name)
		require.False(t, hasMarker(out, 0xE1), "%s keeps an APP1 segment", name)
		_, err := jpeg.Decode(bytes.NewReader(out))
		require.NoError(t, err, "%s is a valid JPEG", name)
	}
}

// hasMarker reports whether a JPEG header (before start of scan) has a
// segment with the given marker.
func hasMarker(b []byte, marker byte) bool {
	i := 2
	for i+4 <= len(b) && b[i] == 0xFF {
		m := b[i+1]
		if m == 0xDA {
			return false
		}
		if m == marker {
			return true
		}
		i += 2 + int(b[i+2])<<8 + int(b[i+3])
	}
	return false
}

func TestProcessImage_AppliesOrientationBeforeStripping(t *testing.T) {
	// 6 = rotate 90° clockwise: a 160×80 landscape is shown 80×160, and
	// the red top-left quadrant ends up top-right.
	src := withExif(encodeJPEG(t, testPicture(160, 80)), 6)
	p, err := portfolio.DefaultLimits.ProcessImage(src)
	require.NoError(t, err)
	require.Equal(t, 80, p.Width)
	require.Equal(t, 160, p.Height)

	img, err := jpeg.Decode(bytes.NewReader(p.Full))
	require.NoError(t, err)
	r, _, b, _ := img.At(70, 10).RGBA()
	require.Greater(t, r, b, "top-right is red after rotating clockwise")
	r, _, b, _ = img.At(10, 10).RGBA()
	require.Greater(t, b, r, "top-left is blue after rotating clockwise")
}

func TestProcessImage_ResizesAndMakesThumbnail(t *testing.T) {
	lim := portfolio.DefaultLimits
	lim.FullLongSide, lim.ThumbLongSide = 400, 100
	p, err := lim.ProcessImage(encodePNG(t, testPicture(1000, 500)))
	require.NoError(t, err)
	require.Equal(t, 400, p.Width)
	require.Equal(t, 200, p.Height)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(p.Thumb))
	require.NoError(t, err)
	require.Equal(t, image.Point{100, 50}, image.Point{cfg.Width, cfg.Height})

	small, err := lim.ProcessImage(encodePNG(t, testPicture(120, 90)))
	require.NoError(t, err)
	require.Equal(t, 120, small.Width, "small photos are never upscaled")
}

func TestProcessImage_Rejects(t *testing.T) {
	lim := portfolio.DefaultLimits
	lim.MaxPixels = 300 * 300
	jpg := encodeJPEG(t, testPicture(200, 120))
	cases := []struct {
		name string
		body []byte
		want error
	}{
		{"pdf", []byte("%PDF-1.4\n%âãÏÓ\n1 0 obj"), portfolio.ErrUnsupportedType},
		{"gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), portfolio.ErrUnsupportedType},
		{"html pretending to be an image", []byte("<html><script>alert(1)</script></html>"), portfolio.ErrUnsupportedType},
		{"truncated jpeg", jpg[:len(jpg)/3], portfolio.ErrInvalidImage},
		{"too small", encodeJPEG(t, testPicture(20, 20)), portfolio.ErrInvalidImage},
		{"too many pixels", encodePNG(t, testPicture(400, 400)), portfolio.ErrTooLarge},
		{"too many bytes", append(append([]byte{}, jpg...), make([]byte, lim.MaxPhotoBytes)...), portfolio.ErrTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := lim.ProcessImage(tc.body)
			require.ErrorIs(t, err, tc.want)
		})
	}
}
