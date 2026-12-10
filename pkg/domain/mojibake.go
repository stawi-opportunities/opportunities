package domain

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// RepairMojibake reverses UTF-8 text that was decoded as Latin-1 (or
// Windows-1252) and encoded as UTF-8 again: "SGS â\u0080\u0093 the world's"
// becomes "SGS – the world's", "Weâ€™re" becomes "We’re" and
// "testing,Â inspection" becomes "testing, inspection". RemoteOK's
// API serves most descriptions like this.
//
// Only sequences that start with the telltale Ã, Â or â and read back as one
// valid UTF-8 character are replaced, so correct text (São Paulo, pâte, Âge,
// naïve) and text mixing correct and broken characters keep every correct
// character. It is idempotent; text broken twice is repaired twice over.
func RepairMojibake(s string) string {
	for range 2 {
		next := repairMojibakeOnce(s)
		if next == s {
			break
		}
		s = next
	}
	return s
}

// HasMojibake reports whether RepairMojibake would change s.
func HasMojibake(s string) bool { return RepairMojibake(s) != s }

func repairMojibakeOnce(s string) string {
	if !strings.ContainsAny(s, "ÃÂâ") {
		return s
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	for i := 0; i < len(runes); {
		if r, n := mojibakeAt(runes[i:]); n > 0 {
			b.WriteRune(r)
			i += n
			changed = true
			continue
		}
		b.WriteRune(runes[i])
		i++
	}
	if !changed {
		return s
	}
	return b.String()
}

// mojibakeAt decodes the broken character that starts runes, if any: a lead
// Â (0xC2), Ã (0xC3) or â (0xE2) and the continuation bytes its UTF-8 form
// needs, each written as the Latin-1 or Windows-1252 character of that byte.
// It returns the character and the number of runes it replaces, or 0.
func mojibakeAt(runes []rune) (rune, int) {
	var need int
	switch runes[0] {
	case 'Â', 'Ã':
		need = 2
	case 'â':
		need = 3
	default:
		return 0, 0
	}
	if len(runes) < need {
		return 0, 0
	}
	buf := make([]byte, 0, need)
	for _, r := range runes[:need] {
		c, ok := latinByte(r)
		if !ok {
			return 0, 0
		}
		buf = append(buf, c)
	}
	r, size := utf8.DecodeRune(buf)
	if r == utf8.RuneError || size != need {
		return 0, 0
	}
	return r, need
}

// latinByte is the byte a Latin-1 or Windows-1252 decoder turned into r.
func latinByte(r rune) (byte, bool) {
	if r >= 0x80 && r <= 0xFF {
		return byte(r), true
	}
	if c, ok := charmap.Windows1252.EncodeRune(r); ok && c >= 0x80 {
		return c, true
	}
	return 0, false
}
