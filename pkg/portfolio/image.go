package portfolio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// Image errors (mapped to HTTP problem codes by the handler).
var (
	ErrUnsupportedType = errors.New("portfolio: only JPEG, PNG and WebP photos are accepted")
	ErrInvalidImage    = errors.New("portfolio: the photo could not be read")
	ErrTooLarge        = errors.New("portfolio: the photo is too large")
)

// Processed is a re-encoded photo. Re-encoding from decoded pixels keeps no
// metadata segment of the upload (EXIF, GPS, XMP, ICC, comments).
type Processed struct {
	Full          []byte
	Thumb         []byte
	Width, Height int
}

// SniffType returns the image MIME type detected from the bytes (the
// client's Content-Type and file name are ignored).
func SniffType(body []byte) string {
	switch ct := http.DetectContentType(body); ct {
	case "image/jpeg", "image/png", "image/webp":
		return ct
	default:
		return ""
	}
}

// ProcessImage validates, orients, resizes and re-encodes an uploaded photo
// to JPEG. The thumbnail is derived from the oriented full image.
func (l Limits) ProcessImage(body []byte) (*Processed, error) {
	if int64(len(body)) > l.MaxPhotoBytes {
		return nil, ErrTooLarge
	}
	ct := SniffType(body)
	if ct == "" {
		return nil, ErrUnsupportedType
	}
	var (
		cfg    image.Config
		err    error
		decode func([]byte) (image.Image, error)
	)
	switch ct {
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(body))
		decode = func(b []byte) (image.Image, error) { return jpeg.Decode(bytes.NewReader(b)) }
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(body))
		decode = func(b []byte) (image.Image, error) { return png.Decode(bytes.NewReader(b)) }
	case "image/webp":
		cfg, err = webp.DecodeConfig(bytes.NewReader(body))
		decode = func(b []byte) (image.Image, error) { return webp.Decode(bytes.NewReader(b)) }
	}
	if err != nil {
		return nil, ErrInvalidImage
	}
	// Refuse decompression bombs before allocating pixels.
	if cfg.Width < l.MinSide || cfg.Height < l.MinSide {
		return nil, ErrInvalidImage
	}
	if int64(cfg.Width)*int64(cfg.Height) > l.pixelBudget(ct, cfg, body) {
		return nil, ErrTooLarge
	}
	src, err := decode(body)
	if err != nil {
		return nil, ErrInvalidImage
	}
	orientation := 1
	if ct == "image/jpeg" {
		orientation = JPEGOrientation(body)
	}

	full := orient(scaleToLongSide(src, l.FullLongSide), orientation)
	thumb := scaleSmall(full, l.ThumbLongSide)

	fullBytes, err := encodeJPEG(full, l.JPEGQuality)
	if err != nil {
		return nil, err
	}
	thumbBytes, err := encodeJPEG(thumb, l.ThumbJPEGQuality)
	if err != nil {
		return nil, err
	}
	b := full.Bounds()
	return &Processed{Full: fullBytes, Thumb: thumbBytes, Width: b.Dx(), Height: b.Dy()}, nil
}

// pixelBudget is the most pixels a photo of this kind may declare. Decoders
// need far more memory per pixel for some kinds: 16-bit images hold 8 bytes
// a pixel; CMYK JPEGs decode to CMYK and are converted; progressive JPEGs
// keep int32 coefficient buffers for the whole image. Those get the smaller
// HeavyMaxPixels budget (TestProcessImage_PeakMemory measures it).
func (l Limits) pixelBudget(ct string, cfg image.Config, body []byte) int64 {
	switch cfg.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model, color.Alpha16Model, color.CMYKModel:
		return int64(l.HeavyMaxPixels)
	}
	if ct == "image/jpeg" && jpegProgressive(body) {
		return int64(l.HeavyMaxPixels)
	}
	return int64(l.MaxPixels)
}

// jpegProgressive reports whether a JPEG must get the heavy budget. It
// walks the header the way image/jpeg does — bytes between segments that are
// not 0xFF are skipped, as the decoder skips them, and 0xFF fill bytes are
// ignored — and returns false only when it reaches a baseline or extended
// sequential frame (SOF0/SOF1). A progressive frame, any other frame type,
// or a header it cannot follow counts as heavy, so a crafted header cannot
// hide a progressive frame from the budget.
func jpegProgressive(b []byte) bool {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return true
	}
	i := 2
	for {
		// Skip extraneous bytes up to the next 0xFF, then fill bytes.
		for i < len(b) && b[i] != 0xFF {
			i++
		}
		for i < len(b) && b[i] == 0xFF {
			i++
		}
		if i >= len(b) {
			return true
		}
		marker := b[i]
		i++
		switch {
		case marker == 0x00:
			continue // a stuffed 0xFF00 is not a marker
		case marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01:
			continue // no length
		case marker == 0xC0 || marker == 0xC1:
			return false
		case marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC:
			return true // progressive, lossless or arithmetic
		case marker == 0xDA || marker == 0xD9:
			return true // scan or end before any frame header
		}
		if i+2 > len(b) {
			return true
		}
		n := int(binary.BigEndian.Uint16(b[i : i+2]))
		if n < 2 {
			return true
		}
		i += n
	}
}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, errors.Join(ErrInvalidImage, err)
	}
	return buf.Bytes(), nil
}

// fitLongSide is (w, h) scaled so the long side is at most longSide (never
// upscaled).
func fitLongSide(w, h, longSide int) (int, int) {
	if w >= h && w > longSide {
		return longSide, max(1, h*longSide/w)
	}
	if h > w && h > longSide {
		return max(1, w*longSide/h), longSide
	}
	return w, h
}

// opaque returns an RGBA canvas of w×h filled white: JPEG has no alpha, so
// transparent areas become white.
func opaque(w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	return dst
}

// scaleToLongSide returns an opaque RGBA copy of src whose long side is at
// most longSide (never upscaled), without the full-resolution scratch
// buffers a convolution kernel allocates (x/image/draw's kernels hold
// 32 bytes per destination-width × source-height, over 150 MB for a 12 MP
// photo). A large reduction goes bilinear to twice the target, then a 2×2
// box average (which anti-aliases); a small one goes bilinear directly.
func scaleToLongSide(src image.Image, longSide int) *image.RGBA {
	sb := src.Bounds()
	tw, th := fitLongSide(sb.Dx(), sb.Dy(), longSide)
	if sb.Dx() > 2*tw && sb.Dy() > 2*th {
		mid := opaque(2*tw, 2*th)
		draw.ApproxBiLinear.Scale(mid, mid.Bounds(), src, sb, draw.Over, nil)
		return halve(mid)
	}
	dst := opaque(tw, th)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, sb, draw.Over, nil)
	return dst
}

// scaleSmall is scaleToLongSide for an already small opaque image (the
// thumbnail from the full image): a kernel's scratch is small here, so it
// uses Catmull-Rom for the sharper result.
func scaleSmall(src *image.RGBA, longSide int) *image.RGBA {
	sb := src.Bounds()
	tw, th := fitLongSide(sb.Dx(), sb.Dy(), longSide)
	dst := opaque(tw, th)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, sb, draw.Over, nil)
	return dst
}

// halve averages each 2×2 block of an even-sized opaque RGBA image.
func halve(src *image.RGBA) *image.RGBA {
	w, h := src.Bounds().Dx()/2, src.Bounds().Dy()/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := src.PixOffset(2*x, 2*y)
			b := src.PixOffset(2*x, 2*y+1)
			d := dst.PixOffset(x, y)
			for c := 0; c < 4; c++ {
				sum := int(src.Pix[a+c]) + int(src.Pix[a+4+c]) + int(src.Pix[b+c]) + int(src.Pix[b+4+c])
				dst.Pix[d+c] = uint8((sum + 2) / 4)
			}
		}
	}
	return dst
}

// orient applies an EXIF orientation (1..8) so the stored photo displays
// upright without its metadata.
func orient(src *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			si := src.PixOffset(sx, sy)
			di := dst.PixOffset(x, y)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}

// JPEGOrientation reads the EXIF orientation tag (0x0112) of a JPEG, or 1
// when there is none or it cannot be read.
func JPEGOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return 1
		}
		marker := b[i+1]
		if marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			i += 2
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // start of scan / end: no more headers
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(b) {
			return 1
		}
		seg := b[i+4 : i+2+segLen]
		if marker == 0xE1 && len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + segLen
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	ifd := int(bo.Uint32(t[4:8]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[ifd : ifd+2]))
	for k := 0; k < n; k++ {
		e := ifd + 2 + k*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:e+2]) == 0x0112 {
			v := int(bo.Uint16(t[e+8 : e+10]))
			if v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}
