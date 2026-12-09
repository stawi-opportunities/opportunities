package extraction

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"
)

// The .doc fixtures in testdata were written by LibreOffice ("MS Word 97"
// export) from small HTML CVs.

func readDOCFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return b
}

func TestExtractTextFromDOC_ReadsRealWord97Files(t *testing.T) {
	cases := []struct {
		fixture string
		want    []string
		notWant []string
	}{
		{
			fixture: "cv_ascii.doc",
			want: []string{
				"Grace Achieng",
				"Cook and house manager, Kisumu",
				"Phone: 0712 345 678.",
				"grace@example.com",
				"Head cook, Lakeside Hotel",
				"House help, private home",
				"Skills: baking, menu planning, food safety.",
			},
			// The hyperlink's field code is markup, not CV text.
			notWant: []string{"HYPERLINK", "mailto:"},
		},
		{
			fixture: "cv_unicode.doc",
			want: []string{
				"Zoë Müller – café supervisor “Nairobi”",
				"Ελληνικά, 中文",
				"Price € 120",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			text, err := ExtractTextFromDOC(readDOCFixture(t, tc.fixture))
			require.NoError(t, err)
			for _, w := range tc.want {
				require.Contains(t, text, w)
			}
			for _, nw := range tc.notWant {
				require.NotContains(t, text, nw)
			}
			require.NotContains(t, text, "  ", "whitespace is collapsed")
		})
	}
}

// --- synthetic WordDocument / table streams --------------------------------

// fibLayout mirrors the Word 97 FIB: base (32) + csw + fibRgW (14 words)
// + cslw + fibRgLw (22 longs) + cbRgFcLcb + fibRgFcLcb97 (93 pairs).
const (
	testFIBccpText = 32 + 2 + 28 + 2 + 12
	testFIBRgFcLcb = 32 + 2 + 28 + 2 + 88 + 2
	testFIBClx     = testFIBRgFcLcb + 33*8
	testFIBLen     = testFIBRgFcLcb + 93*8
)

type testPiece struct {
	text       string
	compressed bool
	// fc overrides the computed file offset when non-zero.
	fc uint32
}

type testDOC struct {
	nFib       uint16
	flags      uint16
	ccpText    int32 // -1: sum of piece lengths
	pieces     []testPiece
	clxPrefix  []byte // bytes before the Pcdt (Prc entries)
	clxRaw     []byte // replaces the generated Clx when non-nil
	cps        []uint32
	clxOffset  uint32 // fcClx override when non-zero
	clxLenPlus int32  // added to lcbClx
}

func u16le(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }
func u32le(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

// build returns (WordDocument, 1Table) streams.
func (d testDOC) build() ([]byte, []byte) {
	word := make([]byte, testFIBLen)
	binary.LittleEndian.PutUint16(word[0:], docWIdent)
	nFib := d.nFib
	if nFib == 0 {
		nFib = 0x00C1
	}
	binary.LittleEndian.PutUint16(word[2:], nFib)
	binary.LittleEndian.PutUint16(word[0x0A:], d.flags|0x0200) // 1Table
	binary.LittleEndian.PutUint16(word[32:], 14)
	binary.LittleEndian.PutUint16(word[32+2+28:], 22)
	binary.LittleEndian.PutUint16(word[testFIBRgFcLcb-2:], 93)

	var cps []uint32
	var pcds []byte
	cp := uint32(0)
	total := int32(0)
	for _, p := range d.pieces {
		fc := uint32(len(word))
		var n uint32
		if p.compressed {
			word = append(word, []byte(p.text)...)
			n = uint32(len(p.text))
			fc = fc*2 | 0x40000000
		} else {
			units := utf16.Encode([]rune(p.text))
			for _, u := range units {
				word = append(word, u16le(u)...)
			}
			n = uint32(len(units))
		}
		if p.fc != 0 {
			fc = p.fc
		}
		cps = append(cps, cp)
		cp += n
		total += int32(n)
		pcds = append(pcds, 0, 0)
		pcds = append(pcds, u32le(fc)...)
		pcds = append(pcds, 0, 0)
	}
	cps = append(cps, cp)
	if d.cps != nil {
		cps = d.cps
	}
	ccp := d.ccpText
	if ccp == -1 {
		ccp = total
	}
	binary.LittleEndian.PutUint32(word[testFIBccpText:], uint32(ccp))

	var plc []byte
	for _, c := range cps {
		plc = append(plc, u32le(c)...)
	}
	plc = append(plc, pcds...)
	clx := append([]byte{}, d.clxPrefix...)
	clx = append(clx, 0x02)
	clx = append(clx, u32le(uint32(len(plc)))...)
	clx = append(clx, plc...)
	if d.clxRaw != nil {
		clx = d.clxRaw
	}
	table := append(make([]byte, 16), clx...)
	fcClx := uint32(16)
	if d.clxOffset != 0 {
		fcClx = d.clxOffset
	}
	binary.LittleEndian.PutUint32(word[testFIBClx:], fcClx)
	binary.LittleEndian.PutUint32(word[testFIBClx+4:], uint32(int32(len(clx))+d.clxLenPlus))
	return word, table
}

func TestDOCText_DecodesPieces(t *testing.T) {
	cases := []struct {
		name string
		doc  testDOC
		want string
	}{
		{
			name: "compressed cp1252 piece",
			doc:  testDOC{ccpText: -1, pieces: []testPiece{{text: "Cook\rcaf\xe9 \x93Nairobi\x94 \x80 5", compressed: true}}},
			want: "Cook café “Nairobi” € 5",
		},
		{
			name: "utf-16 piece",
			doc:  testDOC{ccpText: -1, pieces: []testPiece{{text: "Mpishi 中文 Ελληνικά"}}},
			want: "Mpishi 中文 Ελληνικά",
		},
		{
			name: "mixed pieces in order",
			doc: testDOC{ccpText: -1, pieces: []testPiece{
				{text: "Watchman, ", compressed: true},
				{text: "Mombasa – "},
				{text: "night shifts", compressed: true},
			}},
			want: "Watchman, Mombasa – night shifts",
		},
		{
			name: "field code dropped, field result kept",
			doc: testDOC{ccpText: -1, pieces: []testPiece{
				{text: "Email \x13 HYPERLINK \"mailto:a@b.c\" \x14a@b.c\x15 done", compressed: true},
			}},
			want: "Email a@b.c done",
		},
		{
			name: "nested fields",
			doc: testDOC{ccpText: -1, pieces: []testPiece{
				{text: "x \x13 IF \x13 PAGE \x14 1\x15 \x14yes\x15 y", compressed: true},
			}},
			want: "x yes y",
		},
		{
			name: "table cell marks and control characters become spaces or vanish",
			doc: testDOC{ccpText: -1, pieces: []testPiece{
				{text: "2019\x07Head cook\x07\x07Tab\there\x0bline\x0cpage\x01\x08pic\x1enon\x1fbreak", compressed: true},
			}},
			want: "2019 Head cook Tab here line pagepic-nonbreak",
		},
		{
			name: "only the main document text (ccpText) is read",
			doc: testDOC{ccpText: 9, pieces: []testPiece{
				{text: "Main textFOOTNOTE TEXT", compressed: true},
			}},
			want: "Main text",
		},
		{
			name: "Prc entries before the Pcdt are skipped",
			doc: testDOC{
				ccpText:   -1,
				clxPrefix: append([]byte{0x01}, append(u16le(3), 0xAA, 0xBB, 0xCC)...),
				pieces:    []testPiece{{text: "after prc", compressed: true}},
			},
			want: "after prc",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			word, table := tc.doc.build()
			got, err := docText(word, nil, table)
			require.NoError(t, err)
			got, err = finishCVText(got)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestDOCText_RejectsMalformedStreams(t *testing.T) {
	good, goodTable := testDOC{ccpText: -1, pieces: []testPiece{{text: "hello", compressed: true}}}.build()

	cases := []struct {
		name    string
		word    []byte
		table   []byte
		wantErr error // nil: any error
	}{
		{name: "empty WordDocument", word: nil, table: goodTable},
		{name: "truncated FIB", word: good[:100], table: goodTable},
		{name: "wrong magic", word: func() []byte { w := clone(good); w[0] = 0; return w }(), table: goodTable},
		{name: "Word 6/95 file", word: func() []byte {
			w, _ := testDOC{nFib: 0x0065, ccpText: -1, pieces: []testPiece{{text: "x", compressed: true}}}.build()
			return w
		}(), table: goodTable, wantErr: ErrCVDocumentUnsupported},
		{name: "encrypted", word: func() []byte {
			w, _ := testDOC{flags: 0x0100, ccpText: -1, pieces: []testPiece{{text: "x", compressed: true}}}.build()
			return w
		}(), table: goodTable, wantErr: ErrCVDocumentUnsupported},
		{name: "missing table stream", word: good, table: nil},
		{name: "Clx outside table stream", word: func() []byte {
			w, _ := testDOC{clxOffset: 1 << 30, ccpText: -1, pieces: []testPiece{{text: "x", compressed: true}}}.build()
			return w
		}(), table: goodTable},
		{name: "Clx length overruns table", word: func() []byte {
			w, _ := testDOC{clxLenPlus: 1000, ccpText: -1, pieces: []testPiece{{text: "x", compressed: true}}}.build()
			return w
		}(), table: goodTable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := docText(tc.word, nil, tc.table)
			require.Error(t, err)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			}
		})
	}

	builtCases := []struct {
		name    string
		doc     testDOC
		wantErr error
	}{
		{name: "unknown Clx entry", doc: testDOC{ccpText: -1, clxRaw: []byte{0x07, 0, 0, 0, 0}}},
		{name: "Prc overruns Clx", doc: testDOC{ccpText: -1, clxRaw: append([]byte{0x01}, u16le(500)...)}},
		{name: "negative Prc size", doc: testDOC{ccpText: -1, clxRaw: append([]byte{0x01}, u16le(0xFFFF)...)}},
		{name: "PlcPcd size not 4+12n", doc: testDOC{ccpText: -1, clxRaw: append([]byte{0x02}, append(u32le(5), 0, 0, 0, 0, 0)...)}},
		{name: "piece beyond WordDocument", doc: testDOC{ccpText: -1, pieces: []testPiece{{text: "abc", compressed: true, fc: 0x40000000 | 0x0FFFFFF0}}}},
		{name: "utf-16 piece beyond WordDocument", doc: testDOC{ccpText: -1, pieces: []testPiece{{text: "abc", fc: 0x0FFFFFF0}}}},
		{name: "descending character positions", doc: testDOC{ccpText: -1, pieces: []testPiece{{text: "ab", compressed: true}, {text: "cd", compressed: true}}, cps: []uint32{0, 3, 2}}},
		{name: "negative ccpText", doc: testDOC{ccpText: -5, pieces: []testPiece{{text: "ab", compressed: true}}}},
	}
	for _, tc := range builtCases {
		t.Run(tc.name, func(t *testing.T) {
			word, table := tc.doc.build()
			_, err := docText(word, nil, table)
			require.Error(t, err)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			}
		})
	}
}

// Every piece may point at the same bytes, so a small file can claim far
// more text than ccpText. Only ccpText characters are ever decoded.
func TestDOCText_DecodesOnlyCcpTextOfOverlappingPieces(t *testing.T) {
	const chunk = 64 << 10
	text := strings.Repeat("a", chunk)
	pieces := make([]testPiece, 0, 64)
	for range 64 {
		pieces = append(pieces, testPiece{text: text, compressed: true, fc: 0x40000000 | uint32(testFIBLen*2)})
	}
	// ccpText ends inside the second piece.
	const ccp = chunk + chunk/2
	word, table := testDOC{ccpText: ccp, pieces: pieces}.build()
	var got string
	var err error
	grew := heapGrowth(func() { got, err = docText(word, nil, table) })
	require.NoError(t, err)
	require.Len(t, got, ccp, "64 pieces claim 4 MiB; only ccpText is decoded")
	require.Less(t, grew, uint64(16*chunk)+uint64(4*len(word)), "decoding is bounded by ccpText")
}

func TestDOCText_RejectsATextLengthOverTheCap(t *testing.T) {
	word, table := testDOC{ccpText: MaxCVTextBytes + 1, pieces: []testPiece{{text: "a", compressed: true}}}.build()
	_, err := docText(word, nil, table)
	require.ErrorIs(t, err, ErrCVDocumentTooLarge)
}

func TestDOCText_ReadsThe0TableWhenFlagged(t *testing.T) {
	d := testDOC{ccpText: -1, pieces: []testPiece{{text: "zero table", compressed: true}}}
	word, table := d.build()
	binary.LittleEndian.PutUint16(word[0x0A:], binary.LittleEndian.Uint16(word[0x0A:])&^0x0200)
	got, err := docText(word, table, nil)
	require.NoError(t, err)
	require.Equal(t, "zero table", got)
	_, err = docText(word, nil, table)
	require.Error(t, err, "the 1Table is not read when the FIB names the 0Table")
}

func TestExtractTextFromDOC_RejectsNonDOC(t *testing.T) {
	cases := map[string][]byte{
		"empty":     nil,
		"plain":     []byte("not a word file"),
		"docx zip":  buildZip(t, zipPart{name: "word/document.xml", body: docxXML("")}),
		"truncated": readDOCFixture(t, "cv_ascii.doc")[:1024],
		"oversized": make([]byte, MaxCVFileBytes+1),
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ExtractTextFromDOC(doc)
			require.Error(t, err)
		})
	}
	_, err := ExtractTextFromDOC(make([]byte, MaxCVFileBytes+1))
	require.ErrorIs(t, err, ErrCVDocumentTooLarge)
}

// Flipping bytes across a real file must never panic (the recover in
// ExtractTextFromDOC would hide one, so its error is checked) or hang.
func TestExtractTextFromDOC_CorruptedFilesDoNotPanic(t *testing.T) {
	for _, name := range []string{"cv_ascii.doc", "cv_unicode.doc"} {
		orig := readDOCFixture(t, name)
		for i := 0; i < len(orig); i += 7 {
			doc := clone(orig)
			doc[i] ^= 0xFF
			_, err := ExtractTextFromDOC(doc)
			if err != nil {
				require.NotContains(t, err.Error(), "malformed compound file", "%s byte %d: the container reader panicked", name, i)
			}
		}
	}
}

func FuzzExtractTextFromDOC(f *testing.F) {
	for _, name := range []string{"cv_ascii.doc", "cv_unicode.doc"} {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		text, err := ExtractTextFromDOC(data)
		if err == nil && len(text) > MaxCVTextBytes {
			t.Fatalf("text of %d bytes exceeds the cap", len(text))
		}
		if err != nil && text != "" {
			t.Fatal("text returned with an error")
		}
		_ = errors.Unwrap(err)
	})
}

func clone(b []byte) []byte { return append([]byte(nil), b...) }
