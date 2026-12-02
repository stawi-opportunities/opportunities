package extraction

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// --- DOCX fixtures ---------------------------------------------------------

type zipPart struct {
	name string
	body []byte
}

func buildZip(t *testing.T, parts ...zipPart) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: p.name, Method: zip.Deflate})
		require.NoError(t, err)
		_, err = w.Write(p.body)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// streamedZipEntry deflates size bytes of filler into a single entry
// without ever holding the uncompressed bytes, the way a real bomb is built.
func streamedZipEntry(t *testing.T, name string, prefix string, filler byte, size int64) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
	require.NoError(t, err)
	_, err = w.Write([]byte(prefix))
	require.NoError(t, err)
	chunk := bytes.Repeat([]byte{filler}, 1<<20)
	for written := int64(0); written < size; written += int64(len(chunk)) {
		_, err = w.Write(chunk)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func docxXML(body string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		body + `</w:body></w:document>`)
}

// heapGrowth runs fn and returns the bytes it allocated.
func heapGrowth(fn func()) uint64 {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func TestExtractTextFromDOCX_ReadsRunsAndParagraphs(t *testing.T) {
	doc := buildZip(t,
		zipPart{"[Content_Types].xml", []byte(`<Types/>`)},
		zipPart{docxDocumentPart, docxXML(
			`<w:p><w:r><w:t>Jane</w:t></w:r><w:r><w:t xml:space="preserve"> Doe</w:t></w:r></w:p>` +
				`<w:p><w:r><w:t>R&amp;D Engineer</w:t><w:tab/><w:t>Nairobi</w:t></w:r></w:p>` +
				`<w:p><w:r><w:t>Go</w:t><w:br/><w:t>Kubernetes</w:t></w:r></w:p>`)},
	)

	text, err := ExtractTextFromDOCX(doc)

	require.NoError(t, err)
	require.Equal(t, "Jane Doe R&D Engineer Nairobi Go Kubernetes", text)
}

func TestExtractTextFromDOCX_SkipsFallbackAndForeignText(t *testing.T) {
	doc := buildZip(t, zipPart{docxDocumentPart, []byte(
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
			` xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"` +
			` xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"><w:body>` +
			`<w:p><w:r><w:t>Summary</w:t></w:r></w:p>` +
			`<mc:AlternateContent><mc:Choice Requires="wps"><w:p><w:r><w:t>Textbox</w:t></w:r></w:p></mc:Choice>` +
			`<mc:Fallback><w:p><w:r><w:t>Textbox</w:t></w:r></w:p></mc:Fallback></mc:AlternateContent>` +
			`<w:p><m:oMath><m:r><m:t>x</m:t></m:r></m:oMath><w:r><w:t>Skills</w:t></w:r></w:p>` +
			`</w:body></w:document>`)})

	text, err := ExtractTextFromDOCX(doc)

	require.NoError(t, err)
	require.Equal(t, "Summary Textbox Skills", text)
}

func TestExtractTextFromDOCX_RejectsBombs(t *testing.T) {
	cases := []struct {
		name    string
		build   func(t *testing.T) []byte
		tooBig  bool // expect ErrCVDocumentTooLarge specifically
		maxHeap uint64
	}{
		{
			// The audit's bomb: ~400 KB on disk, ~1 GiB of document.xml.
			name: "document.xml expands to 1 GiB",
			build: func(t *testing.T) []byte {
				return streamedZipEntry(t, docxDocumentPart, `<w:document><w:body><w:p><w:r><w:t>`, 'A', 1<<30)
			},
			tooBig:  true,
			maxHeap: 4 * maxDOCXDocumentXMLBytes,
		},
		{
			name: "document.xml just over the cap",
			build: func(t *testing.T) []byte {
				return streamedZipEntry(t, docxDocumentPart, "", ' ', maxDOCXDocumentXMLBytes+1)
			},
			tooBig:  true,
			maxHeap: 4 * maxDOCXDocumentXMLBytes,
		},
		{
			name: "elements nested a million deep",
			build: func(t *testing.T) []byte {
				return buildZip(t, zipPart{docxDocumentPart, []byte(strings.Repeat("<a>", 1<<20))})
			},
			tooBig:  true,
			maxHeap: 64 << 20,
		},
		{
			name: "too many zip entries",
			build: func(t *testing.T) []byte {
				parts := make([]zipPart, 0, maxDOCXEntries+1)
				parts = append(parts, zipPart{docxDocumentPart, docxXML(`<w:p><w:r><w:t>x</w:t></w:r></w:p>`)})
				for i := 0; i < maxDOCXEntries; i++ {
					parts = append(parts, zipPart{fmt.Sprintf("word/media/p%d.bin", i), []byte("x")})
				}
				return buildZip(t, parts...)
			},
			tooBig:  true,
			maxHeap: 32 << 20,
		},
		{
			name: "declared size lies small",
			build: func(t *testing.T) []byte {
				return lyingZip(t, docxDocumentPart, 64<<20, 100)
			},
			maxHeap: 4 * maxDOCXDocumentXMLBytes,
		},
		{
			name: "declared size over the cap",
			build: func(t *testing.T) []byte {
				return lyingZip(t, docxDocumentPart, 1<<10, maxDOCXDocumentXMLBytes+1)
			},
			tooBig:  true,
			maxHeap: 8 << 20,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.build(t)
			require.LessOrEqual(t, len(doc), MaxCVFileBytes, "fixture must pass the upload size cap")

			var err error
			grew := heapGrowth(func() { _, err = ExtractTextFromDOCX(doc) })

			require.Error(t, err)
			if tc.tooBig {
				require.ErrorIs(t, err, ErrCVDocumentTooLarge)
			}
			require.Less(t, grew, tc.maxHeap, "extraction allocated %d bytes", grew)
		})
	}
}

// lyingZip writes one deflated entry of actual bytes whose header claims
// declared bytes uncompressed.
func lyingZip(t *testing.T, name string, actual int, declared uint64) []byte {
	t.Helper()
	plain := bytes.Repeat([]byte{' '}, actual)
	compressed := deflateRaw(t, plain)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               name,
		Method:             zip.Deflate,
		CRC32:              crc32.ChecksumIEEE(plain),
		CompressedSize64:   uint64(len(compressed)),
		UncompressedSize64: declared,
	})
	require.NoError(t, err)
	_, err = w.Write(compressed)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func deflateRaw(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "x", Method: zip.Deflate})
	require.NoError(t, err)
	_, err = w.Write(plain)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	off, err := zr.File[0].DataOffset()
	require.NoError(t, err)
	return buf.Bytes()[off : off+int64(zr.File[0].CompressedSize64)]
}

func TestExtractTextFromDOCX_RejectsNonDOCX(t *testing.T) {
	cases := map[string][]byte{
		"not a zip":            []byte("plain text pretending to be docx"),
		"zip without document": buildZip(t, zipPart{"word/styles.xml", []byte("<styles/>")}),
		"oversized file":       make([]byte, MaxCVFileBytes+1),
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ExtractTextFromDOCX(doc)
			require.Error(t, err)
		})
	}
}

// --- PDF fixtures ----------------------------------------------------------

// pdfObj is one indirect object body (without "n 0 obj"/"endobj").
type pdfObj string

// buildPDF lays out objects 1..n with a correct xref table. trailerExtra is
// appended inside the trailer dictionary.
func buildPDF(objs []pdfObj, trailerExtra string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R %s>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailerExtra, xref)
	return b.Bytes()
}

func flateStream(t *testing.T, dictExtra string, content []byte) pdfObj {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	_, err := zw.Write(content)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return pdfObj(fmt.Sprintf("<< /Length %d /Filter /FlateDecode %s>>\nstream\n%s\nendstream", buf.Len(), dictExtra, buf.Bytes()))
}

// flateBomb deflates size bytes of a text-showing operator stream without
// holding them in memory.
func flateBomb(t *testing.T, size int64) pdfObj {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	require.NoError(t, err)
	_, err = zw.Write([]byte("BT /F1 12 Tf ("))
	require.NoError(t, err)
	chunk := bytes.Repeat([]byte{'A'}, 1<<20)
	for written := int64(0); written < size; written += int64(len(chunk)) {
		_, err = zw.Write(chunk)
		require.NoError(t, err)
	}
	_, err = zw.Write([]byte(") Tj ET"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return pdfObj(fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", buf.Len(), buf.Bytes()))
}

// onePagePDF builds a single-page document whose page tree declares
// count pages.
func onePagePDF(content pdfObj, count int) []byte {
	return buildPDF([]pdfObj{
		"<< /Type /Catalog /Pages 2 0 R >>",
		pdfObj(fmt.Sprintf("<< /Type /Pages /Kids [3 0 R] /Count %d >>", count)),
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		content,
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}, "")
}

func TestExtractTextFromPDF_ReadsText(t *testing.T) {
	doc := onePagePDF(flateStream(t, "", []byte("BT /F1 12 Tf 72 712 Td (Jane Doe Senior Engineer) Tj ET")), 1)

	text, err := ExtractTextFromPDF(doc)

	require.NoError(t, err)
	require.Contains(t, text, "Jane Doe Senior Engineer")
}

// streamOf deflates content repeated n times, never holding the expansion.
func streamOf(t *testing.T, dictExtra string, head, repeat, tail string, n int) pdfObj {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	require.NoError(t, err)
	_, err = zw.Write([]byte(head))
	require.NoError(t, err)
	chunk := []byte(strings.Repeat(repeat, (64<<10)/len(repeat)+1))
	for written := 0; written < n*len(repeat); written += len(chunk) {
		_, err = zw.Write(chunk)
		require.NoError(t, err)
	}
	_, err = zw.Write([]byte(tail))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return pdfObj(fmt.Sprintf("<< /Length %d /Filter /FlateDecode %s>>\nstream\n%s\nendstream", buf.Len(), dictExtra, buf.Bytes()))
}

// Every case is a document the PDF library mishandles in-process: it
// allocates from attacker-chosen numbers, recurses without bound or loops
// forever. Each must come back as an error in bounded time with the
// calling process's heap untouched, because the parse runs in a child.
func TestExtractTextFromPDF_RejectsHostileDocuments(t *testing.T) {
	bt := func(t *testing.T) pdfObj { return flateStream(t, "", []byte("BT ET")) }
	cases := []struct {
		name   string
		build  func(t *testing.T) []byte
		tooBig bool // must be ErrCVDocumentTooLarge; otherwise any error
		// harmless: the library survives it in a classic xref table; the
		// result may be text or an error, but must stay bounded.
		harmless bool
	}{
		{
			name:   "content stream expands to 256 MiB",
			build:  func(t *testing.T) []byte { return onePagePDF(flateBomb(t, 256<<20), 1) },
			tooBig: true,
		},
		{
			name:   "text over the cap",
			build:  func(t *testing.T) []byte { return onePagePDF(flateBomb(t, MaxCVTextBytes+(1<<20)), 1) },
			tooBig: true,
		},
		{
			name:   "page count over the cap",
			build:  func(t *testing.T) []byte { return onePagePDF(bt(t), maxPDFPages+1) },
			tooBig: true,
		},
		{
			name: "trailer /Size sized to exhaust memory",
			build: func(t *testing.T) []byte {
				return bytes.Replace(onePagePDF(bt(t), 1), []byte("/Size 6 "), []byte("/Size 900000000 "), 1)
			},
			harmless: true,
		},
		{
			name: "hex-escaped /Size",
			build: func(t *testing.T) []byte {
				return bytes.Replace(onePagePDF(bt(t), 1), []byte("/Size 6 "), []byte("/Siz#65 900000000 "), 1)
			},
			harmless: true,
		},
		{
			name: "xref subsection starting at two billion",
			build: func(t *testing.T) []byte {
				return bytes.Replace(onePagePDF(bt(t), 1), []byte("xref\n0 6\n"), []byte("xref\n2000000000 6\n"), 1)
			},
			tooBig: true,
		},
		{
			name: "predictor /Columns sized to exhaust memory",
			build: func(t *testing.T) []byte {
				return onePagePDF(flateStream(t, "/DecodeParms << /Predictor 12 /Columns 4000000000 >> ", bytes.Repeat([]byte("BT ET "), 1000)), 1)
			},
		},
		{
			name: "array nested four million deep",
			build: func(t *testing.T) []byte {
				return onePagePDF(streamOf(t, "", "BT ", "[", "] Tj ET", 4<<20), 1)
			},
			tooBig: true,
		},
		{
			name: "32 million operands before one operator",
			build: func(t *testing.T) []byte {
				return onePagePDF(streamOf(t, "", "BT ", "1 ", "Tj ET", 32<<20), 1)
			},
			tooBig: true,
		},
		{
			name: "ToUnicode declares two billion bfchar entries",
			build: func(t *testing.T) []byte {
				return buildPDF([]pdfObj{
					"<< /Type /Catalog /Pages 2 0 R >>",
					"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
					"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
					flateStream(t, "", []byte("BT /F1 12 Tf (x) Tj ET")),
					"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>",
					flateStream(t, "", []byte("begincmap 2000000000 beginbfchar endbfchar endcmap")),
				}, "")
			},
			tooBig: true,
		},
		{
			name: "page tree whose kid is itself",
			build: func(t *testing.T) []byte {
				return buildPDF([]pdfObj{
					"<< /Type /Catalog /Pages 2 0 R >>",
					"<< /Type /Pages /Kids [2 0 R] /Count 1 >>",
				}, "")
			},
			tooBig: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.build(t)
			require.LessOrEqual(t, len(doc), MaxCVFileBytes, "fixture must pass the upload size cap")

			var err error
			start := time.Now()
			grew := heapGrowth(func() { _, err = ExtractTextFromPDF(doc) })

			if !tc.harmless {
				require.Error(t, err)
			}
			if tc.tooBig {
				require.ErrorIs(t, err, ErrCVDocumentTooLarge)
			}
			require.Less(t, time.Since(start), pdfChildWallClock+5*time.Second)
			// The parent holds the document and the capped output, nothing more.
			require.Less(t, grew, uint64(len(doc))+MaxCVTextBytes+(8<<20), "parent allocated %d bytes", grew)
		})
	}
}

func TestPDFChildEnviron_InheritsNothing(t *testing.T) {
	t.Setenv("INFERENCE_API_KEY", "must-not-leak")

	env := pdfChildEnviron()

	require.Equal(t, []string{pdfChildEnv + "=1", "GOMAXPROCS=1", "GOMEMLIMIT=" + pdfChildGoMemLimit, "MALLOC_ARENA_MAX=1"}, env)
}

func TestExtractTextFromPDF_ConcurrentCallsAreBounded(t *testing.T) {
	doc := onePagePDF(flateStream(t, "", []byte("BT /F1 12 Tf 72 712 Td (Jane Doe) Tj ET")), 1)
	const callers = 8
	errs := make(chan error, callers)
	for range callers {
		go func() {
			text, err := ExtractTextFromPDF(doc)
			if err == nil && !strings.Contains(text, "Jane Doe") {
				err = fmt.Errorf("unexpected text %q", text)
			}
			errs <- err
		}()
	}
	for range callers {
		require.NoError(t, <-errs)
	}
	require.Empty(t, pdfChildSlots, "every child slot is released")
}

func TestExtractTextFromPDF_MalformedInputReturnsError(t *testing.T) {
	cases := map[string][]byte{
		"garbage":        []byte("%PDF-1.4\nthis is not a pdf"),
		"unknown filter": onePagePDF(pdfObj("<< /Length 4 /Filter /NoSuchDecode >>\nstream\nabcd\nendstream"), 1),
		"oversized file": append([]byte("%PDF-1.4\n"), make([]byte, MaxCVFileBytes)...),
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			require.NotPanics(t, func() {
				_, err := ExtractTextFromPDF(doc)
				require.Error(t, err)
			})
		})
	}
}

func TestExtractTextFromFile_TooLargeIsTyped(t *testing.T) {
	_, err := ExtractTextFromFile(make([]byte, MaxCVFileBytes+1), "cv.PDF")
	require.True(t, errors.Is(err, ErrCVDocumentTooLarge), "got %v", err)
	require.False(t, strings.Contains(err.Error(), "panic"))
}

// The child must be the OOM killer's first choice, ahead of the service.
func TestPDFChild_RaisesItsOOMScore(t *testing.T) {
	if _, err := os.Stat("/proc/self/oom_score_adj"); err != nil {
		t.Skip("no /proc/self/oom_score_adj on this platform")
	}
	var out, errb bytes.Buffer
	doc := onePagePDF(flateStream(t, "", []byte("BT /F1 12 Tf (ok) Tj ET")), 1)
	// Run the child body in a subprocess: it changes process-wide limits.
	cmd := exec.Command(os.Args[0], "-test.run=^TestPDFChild_HelperReportsOOMScore$")
	cmd.Env = append(os.Environ(), "PDF_CHILD_OOM_HELPER=1")
	cmd.Stdin = bytes.NewReader(doc)
	cmd.Stdout, cmd.Stderr = &out, &errb
	require.NoError(t, cmd.Run(), errb.String())
	require.Contains(t, out.String(), "oom_score_adj=1000")
}

func TestPDFChild_HelperReportsOOMScore(t *testing.T) {
	if os.Getenv("PDF_CHILD_OOM_HELPER") != "1" {
		t.Skip("helper for TestPDFChild_RaisesItsOOMScore")
	}
	var text, errb bytes.Buffer
	code := runPDFChild(os.Stdin, &text, &errb)
	adj, err := os.ReadFile("/proc/self/oom_score_adj")
	require.NoError(t, err)
	fmt.Printf("exit=%d oom_score_adj=%s\n", code, strings.TrimSpace(string(adj)))
}

// A caller waiting for a PDF child slot can give up: the wait honours its
// context instead of blocking.
func TestExtractTextFromPDFContext_SlotWaitHonoursContext(t *testing.T) {
	for range pdfChildConcurrency {
		pdfChildSlots <- struct{}{}
	}
	defer func() {
		for range pdfChildConcurrency {
			<-pdfChildSlots
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	doc := onePagePDF(flateStream(t, "", []byte("BT ET")), 1)

	start := time.Now()
	_, err := ExtractTextFromPDFContext(ctx, doc)

	require.ErrorIs(t, err, ErrPDFParserBusy)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 2*time.Second)
}
