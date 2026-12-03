package portfolio_test

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// gpsMarker is a recognisable string placed inside the EXIF GPS data so a
// test can prove it does not survive processing.
const gpsMarker = "GPS-1.2921S-36.8219E-NAIROBI"

// testPicture is w×h with a red top-left quadrant on blue, so orientation
// changes are observable.
func testPicture(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{0, 0, 255, 255}
			if x < w/2 && y < h/2 {
				c = color.RGBA{255, 0, 0, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}))
	return buf.Bytes()
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// exifSegment builds an APP1 Exif segment (little-endian TIFF) with an
// orientation tag in IFD0 and a GPS IFD holding gpsMarker as an ASCII
// latitude-ref-like value, like a phone camera writes.
func exifSegment(orientation uint16) []byte {
	bo := binary.LittleEndian
	var t bytes.Buffer
	t.WriteString("II")
	_ = binary.Write(&t, bo, uint16(42))
	_ = binary.Write(&t, bo, uint32(8)) // IFD0 at 8
	// IFD0: 2 entries.
	_ = binary.Write(&t, bo, uint16(2))
	// Orientation (SHORT, count 1).
	_ = binary.Write(&t, bo, uint16(0x0112))
	_ = binary.Write(&t, bo, uint16(3))
	_ = binary.Write(&t, bo, uint32(1))
	_ = binary.Write(&t, bo, orientation)
	_ = binary.Write(&t, bo, uint16(0))
	// GPS IFD pointer (LONG).
	gpsIFD := uint32(8 + 2 + 2*12 + 4)
	_ = binary.Write(&t, bo, uint16(0x8825))
	_ = binary.Write(&t, bo, uint16(4))
	_ = binary.Write(&t, bo, uint32(1))
	_ = binary.Write(&t, bo, gpsIFD)
	_ = binary.Write(&t, bo, uint32(0)) // no next IFD
	// GPS IFD: 1 ASCII entry pointing at the marker string.
	strOff := gpsIFD + 2 + 12 + 4
	_ = binary.Write(&t, bo, uint16(1))
	_ = binary.Write(&t, bo, uint16(0x0001))
	_ = binary.Write(&t, bo, uint16(2))
	_ = binary.Write(&t, bo, uint32(len(gpsMarker)+1))
	_ = binary.Write(&t, bo, strOff)
	_ = binary.Write(&t, bo, uint32(0))
	t.WriteString(gpsMarker)
	t.WriteByte(0)

	payload := append([]byte("Exif\x00\x00"), t.Bytes()...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	return append(seg, payload...)
}

// withExif inserts an EXIF segment right after the JPEG SOI marker.
func withExif(jpg []byte, orientation uint16) []byte {
	out := append([]byte{}, jpg[:2]...)
	out = append(out, exifSegment(orientation)...)
	return append(out, jpg[2:]...)
}

func queryOf(t *testing.T, raw string) (exp, sig string) {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u.Query().Get("exp"), u.Query().Get("sig")
}
