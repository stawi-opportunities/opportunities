package extraction

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/richardlehane/mscfb"
	"golang.org/x/text/encoding/charmap"
)

// ErrCVDocumentUnsupported reports a document in a format variant the CV
// reader cannot read: an encrypted Word file or one older than Word 97.
// The caller asks the seeker to save it as PDF or .docx.
var ErrCVDocumentUnsupported = errors.New("cv: unsupported document variant")

// Word 97-2003 binary format ([MS-DOC]). The text lives in the
// WordDocument stream; the piece table (Clx) in the 0Table or 1Table
// stream says which byte ranges hold which characters and whether each
// range is 8-bit (cp1252) or UTF-16LE.
const (
	docWIdent = 0xA5EC
	// docMinNFib is the FIB version of Word 97. Word 6/95 files use an
	// older layout without a Clx this reader understands.
	docMinNFib = 0x00C1

	docFlagEncrypted = 0x0100
	docFlagTable1    = 0x0200

	docFIBBaseLen = 32
	// docClxIndex is fcClx's pair index in FibRgFcLcb97.
	docClxIndex = 33
	// docCcpTextIndex is ccpText's index in FibRgLw97.
	docCcpTextIndex = 3

	docPieceCompressed = 0x40000000
	docPieceFCMask     = 0x3FFFFFFF
	docPCDLen          = 8

	// maxDOCStreams caps the directory entries walked looking for the
	// streams; real files carry a handful, plus a few per embedded object.
	maxDOCStreams = 4096
)

// ExtractTextFromDOC extracts the main document text from Word 97-2003
// (.doc) file bytes. Headers, footers, footnotes and text boxes are not
// read: only the body story (ccpText). Every read is bounded by the file size: stream sizes
// are checked against the bytes actually present, and the decoded text is
// capped at MaxCVTextBytes characters before any of it is decoded.
func ExtractTextFromDOC(data []byte) (text string, err error) {
	if len(data) > MaxCVFileBytes {
		return "", fmt.Errorf("%w: doc is %d bytes", ErrCVDocumentTooLarge, len(data))
	}
	// The compound-file reader is third-party code fed hostile bytes; a
	// panic in it must fail this upload, not the process.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("cv: open doc: malformed compound file: %v", r)
		}
	}()

	streams, err := docStreams(data)
	if err != nil {
		return "", err
	}
	raw, err := docText(streams["WordDocument"], streams["0Table"], streams["1Table"])
	if err != nil {
		return "", err
	}
	return finishCVText(raw)
}

// docStreams reads the root-level streams ExtractTextFromDOC needs.
func docStreams(data []byte) (map[string][]byte, error) {
	r, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("cv: open doc: %w", err)
	}
	out := make(map[string][]byte, 3)
	// read is the bytes copied out so far: a crafted directory can name
	// the same stream many times, each pointing at the whole file.
	read := 0
	for i := 0; ; i++ {
		if i >= maxDOCStreams {
			return nil, fmt.Errorf("%w: doc has more than %d entries", ErrCVDocumentTooLarge, maxDOCStreams)
		}
		f, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("cv: read doc directory: %w", err)
		}
		if len(f.Path) != 0 {
			continue
		}
		switch f.Name {
		case "WordDocument", "0Table", "1Table":
		default:
			continue
		}
		if _, dup := out[f.Name]; dup {
			return nil, fmt.Errorf("cv: open doc: duplicate %s stream", f.Name)
		}
		// A stream cannot hold more bytes than the file does, nor can the
		// streams together.
		if f.Size < 0 || f.Size > int64(len(data)-read) {
			return nil, fmt.Errorf("cv: doc stream %s declares %d bytes in a %d-byte file", f.Name, f.Size, len(data))
		}
		read += int(f.Size)
		buf := make([]byte, f.Size)
		if _, err := io.ReadFull(f, buf); err != nil {
			return nil, fmt.Errorf("cv: read doc stream %s: %w", f.Name, err)
		}
		out[f.Name] = buf
	}
	if out["WordDocument"] == nil {
		return nil, errors.New("cv: open doc: no WordDocument stream")
	}
	return out, nil
}

// docText returns the main document text of a Word 97+ file, with Word's
// control characters turned into spaces and field codes dropped.
func docText(word, table0, table1 []byte) (string, error) {
	fib, err := parseFIB(word)
	if err != nil {
		return "", err
	}
	table := table0
	if fib.table1 {
		table = table1
	}
	if table == nil {
		return "", errors.New("cv: doc: table stream missing")
	}
	if uint64(fib.fcClx)+uint64(fib.lcbClx) > uint64(len(table)) {
		return "", fmt.Errorf("cv: doc: Clx at %d+%d is outside the %d-byte table stream", fib.fcClx, fib.lcbClx, len(table))
	}
	plc, err := pcdt(table[fib.fcClx : fib.fcClx+fib.lcbClx])
	if err != nil {
		return "", err
	}

	n := (len(plc) - 4) / (4 + docPCDLen)
	cps := plc[:4*(n+1)]
	pcds := plc[4*(n+1):]
	cw := &controlWriter{}
	prev := uint32(0)
	for i := range n {
		start := binary.LittleEndian.Uint32(cps[4*i:])
		end := binary.LittleEndian.Uint32(cps[4*(i+1):])
		if start < prev || end < start {
			return "", errors.New("cv: doc: piece table is not in ascending order")
		}
		prev = end
		if start >= fib.ccpText {
			break
		}
		end = min(end, fib.ccpText)
		count := int(end - start)

		fc := binary.LittleEndian.Uint32(pcds[docPCDLen*i+2:])
		if fc&docPieceCompressed != 0 {
			off := int(fc&docPieceFCMask) / 2
			if off+count > len(word) {
				return "", fmt.Errorf("cv: doc: piece %d is outside the WordDocument stream", i)
			}
			for _, c := range word[off : off+count] {
				cw.writeRune(cp1252Rune(c))
			}
			continue
		}
		off := int(fc & docPieceFCMask)
		if off+2*count > len(word) {
			return "", fmt.Errorf("cv: doc: piece %d is outside the WordDocument stream", i)
		}
		units := make([]uint16, count)
		for j := range units {
			units[j] = binary.LittleEndian.Uint16(word[off+2*j:])
		}
		for _, r := range utf16.Decode(units) {
			cw.writeRune(r)
		}
	}
	return cw.b.String(), nil
}

type fibFields struct {
	table1  bool
	ccpText uint32
	fcClx   uint32
	lcbClx  uint32
}

// parseFIB reads the fields of the File Information Block docText needs,
// walking the variable-length FIB sections by their declared counts.
func parseFIB(word []byte) (fibFields, error) {
	var f fibFields
	le := binary.LittleEndian
	short := errors.New("cv: doc: WordDocument stream too short for its FIB")
	if len(word) < docFIBBaseLen+2 {
		return f, short
	}
	if le.Uint16(word[0:]) != docWIdent {
		return f, errors.New("cv: doc: not a Word document")
	}
	if nFib := le.Uint16(word[2:]); nFib < docMinNFib {
		return f, fmt.Errorf("%w: Word file version %#x is older than Word 97", ErrCVDocumentUnsupported, nFib)
	}
	flags := le.Uint16(word[0x0A:])
	if flags&docFlagEncrypted != 0 {
		return f, fmt.Errorf("%w: Word file is password-protected", ErrCVDocumentUnsupported)
	}
	f.table1 = flags&docFlagTable1 != 0

	p := docFIBBaseLen
	csw := int(le.Uint16(word[p:]))
	p += 2 + 2*csw
	if p+2 > len(word) {
		return f, short
	}
	cslw := int(le.Uint16(word[p:]))
	lw := p + 2
	if cslw <= docCcpTextIndex || lw+4*cslw+2 > len(word) {
		return f, short
	}
	ccp := int32(le.Uint32(word[lw+4*docCcpTextIndex:]))
	if ccp < 0 {
		return f, errors.New("cv: doc: negative text length")
	}
	if int64(ccp) > MaxCVTextBytes {
		return f, fmt.Errorf("%w: doc text has %d characters", ErrCVDocumentTooLarge, ccp)
	}
	f.ccpText = uint32(ccp)

	p = lw + 4*cslw
	cbRgFcLcb := int(le.Uint16(word[p:]))
	rg := p + 2
	if cbRgFcLcb <= docClxIndex || rg+8*cbRgFcLcb > len(word) {
		return f, short
	}
	f.fcClx = le.Uint32(word[rg+8*docClxIndex:])
	f.lcbClx = le.Uint32(word[rg+8*docClxIndex+4:])
	return f, nil
}

// pcdt walks the Clx (Prc entries, then one Pcdt) and returns the PlcPcd.
func pcdt(clx []byte) ([]byte, error) {
	le := binary.LittleEndian
	for i := 0; i < len(clx); {
		switch clx[i] {
		case 0x01: // Prc: cbGrpprl (int16) then the grpprl
			if i+3 > len(clx) {
				return nil, errors.New("cv: doc: truncated Prc")
			}
			cb := int(int16(le.Uint16(clx[i+1:])))
			if cb < 0 || i+3+cb > len(clx) {
				return nil, errors.New("cv: doc: Prc overruns the Clx")
			}
			i += 3 + cb
		case 0x02: // Pcdt: lcb (uint32) then the PlcPcd
			if i+5 > len(clx) {
				return nil, errors.New("cv: doc: truncated Pcdt")
			}
			lcb := le.Uint32(clx[i+1:])
			if uint64(i)+5+uint64(lcb) > uint64(len(clx)) {
				return nil, errors.New("cv: doc: PlcPcd overruns the Clx")
			}
			if lcb < 4 || (lcb-4)%(4+docPCDLen) != 0 {
				return nil, fmt.Errorf("cv: doc: PlcPcd of %d bytes is not a piece table", lcb)
			}
			return clx[i+5 : i+5+int(lcb)], nil
		default:
			return nil, fmt.Errorf("cv: doc: unknown Clx entry %#x", clx[i])
		}
	}
	return nil, errors.New("cv: doc: no piece table")
}

var cp1252 = charmap.Windows1252

func cp1252Rune(c byte) rune {
	if c < 0x80 {
		return rune(c)
	}
	return cp1252.DecodeByte(c)
}

// controlWriter maps Word's in-text control characters: paragraph, cell,
// line, page and tab marks become spaces; a field keeps its result and
// drops its code (between 0x13 begin and 0x14 separator); anchors for
// pictures, footnotes and other objects vanish.
type controlWriter struct {
	b strings.Builder
	// fields is a stack, one entry per open field: true while in its code.
	fields []bool
}

const maxDOCFieldDepth = 64

func (w *controlWriter) writeRune(r rune) {
	switch r {
	case 0x13: // field begin
		if len(w.fields) < maxDOCFieldDepth {
			w.fields = append(w.fields, true)
		}
		return
	case 0x14: // field separator: the result follows
		if n := len(w.fields); n > 0 {
			w.fields[n-1] = false
		}
		return
	case 0x15: // field end
		if n := len(w.fields); n > 0 {
			w.fields = w.fields[:n-1]
		}
		return
	}
	for _, inCode := range w.fields {
		if inCode {
			return
		}
	}
	switch {
	case r == 0x07, r == 0x09, r == 0x0B, r == 0x0C, r == 0x0D, r == 0x0E:
		w.b.WriteByte(' ')
	case r == 0x1E: // non-breaking hyphen
		w.b.WriteByte('-')
	case r < 0x20: // object anchors, optional hyphen (0x1F)
	default:
		w.b.WriteRune(r)
	}
}
