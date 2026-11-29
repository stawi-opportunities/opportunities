package extraction

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"
)

// Limits on CV document parsing. A CV upload is at most a few MiB, but
// both DOCX (zip) and PDF (Flate streams) are compressed containers whose
// decoded size an attacker controls. Every limit below is enforced on the
// decoded bytes actually read, never only on sizes the file declares.
const (
	// MaxCVFileBytes caps the raw document handed to the extractors.
	MaxCVFileBytes = 10 << 20
	// MaxCVTextBytes caps the plain text a CV may yield.
	MaxCVTextBytes = 2 << 20

	// maxDOCXEntries caps the zip central directory. Real DOCX files
	// carry tens of parts; thousands means a crafted archive.
	maxDOCXEntries = 2000
	// maxDOCXDocumentXMLBytes caps word/document.xml once decompressed.
	maxDOCXDocumentXMLBytes = 16 << 20

	// maxPDFPages caps the page count of a CV PDF.
	maxPDFPages = 100
	// maxPDFObjects caps the /Size an xref section declares; the PDF
	// library allocates its xref table from it before reading anything.
	maxPDFObjects = 1 << 20
	// maxPDFPredictorColumns caps /Columns in DecodeParms; the PDF library
	// allocates a row buffer of that size and fills it in one read.
	maxPDFPredictorColumns = 1 << 16
	// maxPDFStreamBytes caps the decoded content and ToUnicode streams of
	// the whole document, summed.
	maxPDFStreamBytes = 64 << 20
)

// ErrCVDocumentTooLarge reports a CV whose raw or decoded size, entry
// count or page count exceeds the parsing limits. Callers reject the
// upload; they never retry it.
var ErrCVDocumentTooLarge = errors.New("cv: document exceeds size limits")

const docxDocumentPart = "word/document.xml"

// ExtractTextFromDOCX extracts plain text from DOCX file bytes. The zip is
// opened directly so that the entry count and the decompressed size of
// word/document.xml are bounded before and during the read.
func ExtractTextFromDOCX(data []byte) (string, error) {
	if len(data) > MaxCVFileBytes {
		return "", fmt.Errorf("%w: docx is %d bytes", ErrCVDocumentTooLarge, len(data))
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("cv: open docx: %w", err)
	}
	if len(zr.File) > maxDOCXEntries {
		return "", fmt.Errorf("%w: docx has %d entries", ErrCVDocumentTooLarge, len(zr.File))
	}

	var part *zip.File
	for _, f := range zr.File {
		if f.Name == docxDocumentPart {
			part = f
			break
		}
	}
	if part == nil {
		return "", fmt.Errorf("cv: open docx: %s not found", docxDocumentPart)
	}
	if part.UncompressedSize64 > maxDOCXDocumentXMLBytes {
		return "", fmt.Errorf("%w: %s declares %d bytes", ErrCVDocumentTooLarge, docxDocumentPart, part.UncompressedSize64)
	}

	rc, err := part.Open()
	if err != nil {
		return "", fmt.Errorf("cv: open %s: %w", docxDocumentPart, err)
	}
	defer func() { _ = rc.Close() }()

	// The declared size can lie; the limit reader enforces it on the bytes
	// that actually decompress.
	lr := &limitedReader{r: rc, remaining: maxDOCXDocumentXMLBytes}
	text, err := docxText(lr)
	if lr.exceeded {
		return "", fmt.Errorf("%w: %s exceeds %d bytes decompressed", ErrCVDocumentTooLarge, docxDocumentPart, maxDOCXDocumentXMLBytes)
	}
	if err != nil {
		return "", fmt.Errorf("cv: read %s: %w", docxDocumentPart, err)
	}
	return finishCVText(text)
}

// docxText streams WordprocessingML and returns the text of its w:t runs,
// with a space at each paragraph, tab and line break.
func docxText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var b strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return b.String(), nil
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab", "br", "cr":
				b.WriteByte(' ')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				b.WriteByte(' ')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
}

// ExtractTextFromPDF extracts plain text from PDF file bytes. Before any
// text is decoded, every page content stream and font ToUnicode map is
// decompressed into io.Discard under one shared byte budget, so a Flate
// bomb is rejected without its output ever being held in memory.
func ExtractTextFromPDF(data []byte) (text string, err error) {
	if len(data) > MaxCVFileBytes {
		return "", fmt.Errorf("%w: pdf is %d bytes", ErrCVDocumentTooLarge, len(data))
	}
	if err := pdfPreflight(data); err != nil {
		return "", err
	}
	// The PDF library panics on malformed input (unknown filters, bad
	// predictors, broken xref). A bad upload must fail, not crash the pod.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("cv: malformed pdf: %v", r)
		}
	}()

	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("cv: open pdf: %w", err)
	}
	pages := reader.NumPage()
	if pages > maxPDFPages {
		return "", fmt.Errorf("%w: pdf has %d pages", ErrCVDocumentTooLarge, pages)
	}

	budget := int64(maxPDFStreamBytes)
	drainedFonts := make(map[string]struct{})
	for i := 1; i <= pages; i++ {
		p := reader.Page(i)
		if p.V.IsNull() {
			continue
		}
		if err := drainPDFStreams(p.V.Key("Contents"), &budget); err != nil {
			return "", err
		}
		// Text extraction caches fonts by resource name, so each name's
		// ToUnicode map is decoded once; drain it once too.
		fonts := p.Resources().Key("Font")
		for _, name := range fonts.Keys() {
			if _, seen := drainedFonts[name]; seen {
				continue
			}
			drainedFonts[name] = struct{}{}
			if err := drainPDFStreams(fonts.Key(name).Key("ToUnicode"), &budget); err != nil {
				return "", err
			}
		}
	}

	var b strings.Builder
	fonts := make(map[string]*pdf.Font)
	for i := 1; i <= pages; i++ {
		p := reader.Page(i)
		for _, name := range p.Fonts() {
			if _, ok := fonts[name]; !ok {
				f := p.Font(name)
				fonts[name] = &f
			}
		}
		pageText, err := p.GetPlainText(fonts)
		if err != nil {
			return "", fmt.Errorf("cv: read pdf text: %w", err)
		}
		b.WriteString(pageText)
		if b.Len() > MaxCVTextBytes {
			return "", fmt.Errorf("%w: pdf text exceeds %d bytes", ErrCVDocumentTooLarge, MaxCVTextBytes)
		}
	}
	return b.String(), nil
}

// drainPDFStreams decodes v (a stream or an array of streams) into
// io.Discard, charging the decoded bytes against budget.
func drainPDFStreams(v pdf.Value, budget *int64) error {
	switch v.Kind() {
	case pdf.Array:
		for i := 0; i < v.Len(); i++ {
			if err := drainPDFStreams(v.Index(i), budget); err != nil {
				return err
			}
		}
		return nil
	case pdf.Stream:
		if err := checkPDFDecodeParms(v.Key("DecodeParms")); err != nil {
			return err
		}
		rc := v.Reader()
		defer func() { _ = rc.Close() }()
		n, err := io.Copy(io.Discard, io.LimitReader(rc, *budget+1))
		*budget -= n
		if *budget < 0 {
			return fmt.Errorf("%w: pdf streams exceed %d bytes decoded", ErrCVDocumentTooLarge, maxPDFStreamBytes)
		}
		if err != nil {
			return fmt.Errorf("cv: decode pdf stream: %w", err)
		}
		return nil
	default:
		return nil
	}
}

var (
	pdfSizeRE    = regexp.MustCompile(`/Size\s+(\d+)`)
	pdfColumnsRE = regexp.MustCompile(`/Columns\s+(\d+)(\s+\d+\s+R)?`)
	// An indirect DecodeParms can point into a compressed object stream,
	// where the raw-byte checks below cannot see its /Columns.
	pdfIndirectParmsRE = regexp.MustCompile(`/DecodeParms\s*(\d+\s+\d+\s+R|\[[^\]]*\bR\b)`)
)

// pdfPreflight rejects PDFs whose dictionaries would make the PDF library
// allocate from attacker-chosen sizes. Stream and trailer dictionaries are
// never compressed, so their values are visible in the raw bytes.
func pdfPreflight(data []byte) error {
	for _, m := range pdfSizeRE.FindAllSubmatch(data, -1) {
		if n, err := strconv.ParseInt(string(m[1]), 10, 64); err != nil || n > maxPDFObjects {
			return fmt.Errorf("%w: pdf declares /Size %s", ErrCVDocumentTooLarge, m[1])
		}
	}
	for _, m := range pdfColumnsRE.FindAllSubmatch(data, -1) {
		if len(m[2]) > 0 {
			return fmt.Errorf("%w: pdf uses an indirect /Columns", ErrCVDocumentTooLarge)
		}
		if n, err := strconv.ParseInt(string(m[1]), 10, 64); err != nil || n > maxPDFPredictorColumns {
			return fmt.Errorf("%w: pdf declares /Columns %s", ErrCVDocumentTooLarge, m[1])
		}
	}
	if pdfIndirectParmsRE.Match(data) {
		return fmt.Errorf("%w: pdf uses an indirect /DecodeParms", ErrCVDocumentTooLarge)
	}
	return nil
}

// checkPDFDecodeParms bounds /Columns on a stream about to be decoded,
// resolving indirect values through the library.
func checkPDFDecodeParms(parms pdf.Value) error {
	check := func(p pdf.Value) error {
		if c := p.Key("Columns").Int64(); c < 0 || c > maxPDFPredictorColumns {
			return fmt.Errorf("%w: pdf stream declares /Columns %d", ErrCVDocumentTooLarge, c)
		}
		return nil
	}
	if parms.Kind() == pdf.Array {
		for i := 0; i < parms.Len(); i++ {
			if err := check(parms.Index(i)); err != nil {
				return err
			}
		}
		return nil
	}
	return check(parms)
}

// finishCVText collapses whitespace and enforces the text cap.
func finishCVText(raw string) (string, error) {
	text := strings.Join(strings.FieldsFunc(raw, unicode.IsSpace), " ")
	if len(text) > MaxCVTextBytes {
		return "", fmt.Errorf("%w: text exceeds %d bytes", ErrCVDocumentTooLarge, MaxCVTextBytes)
	}
	return text, nil
}

// limitedReader is io.LimitReader that records whether the limit was hit,
// so a truncated read is reported as an overrun instead of a parse error.
type limitedReader struct {
	r         io.Reader
	remaining int64
	exceeded  bool
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		// Probe one byte: EOF here means the input fit exactly.
		var one [1]byte
		n, err := l.r.Read(one[:])
		if n > 0 {
			l.exceeded = true
			return 0, ErrCVDocumentTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}
