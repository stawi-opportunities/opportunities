package extraction

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// Limits on CV document parsing. A CV upload is at most a few MiB, but
// both DOCX (zip) and PDF (Flate streams) are compressed containers whose
// decoded size an attacker controls. Every limit below is enforced on the
// decoded bytes actually read, never only on sizes the file declares.
// PDF limits live in cv_pdf.go.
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
	// maxDOCXDepth caps element nesting; the XML decoder keeps a frame per
	// open element. Real documents nest a few dozen deep.
	maxDOCXDepth = 256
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

const (
	wordprocessingML = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	markupCompat     = "http://schemas.openxmlformats.org/markup-compatibility/2006"
)

// docxText streams WordprocessingML and returns the text of its w:t runs,
// with a space at each paragraph, tab and line break. mc:Fallback subtrees
// repeat their mc:Choice sibling and are skipped.
func docxText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var b strings.Builder
	// skipFrom is the depth of the mc:Fallback being skipped, 0 when none.
	depth, skipFrom, inText := 0, 0, false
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
			depth++
			if depth > maxDOCXDepth {
				return "", fmt.Errorf("%w: docx nests deeper than %d elements", ErrCVDocumentTooLarge, maxDOCXDepth)
			}
			if skipFrom == 0 && t.Name.Space == markupCompat && t.Name.Local == "Fallback" {
				skipFrom = depth
			}
			if skipFrom != 0 || t.Name.Space != wordprocessingML {
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab", "br", "cr":
				b.WriteByte(' ')
			}
		case xml.EndElement:
			if skipFrom == depth {
				skipFrom = 0
			}
			depth--
			if skipFrom != 0 || t.Name.Space != wordprocessingML {
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				b.WriteByte(' ')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
				if b.Len() > MaxCVTextBytes {
					return "", fmt.Errorf("%w: docx text exceeds %d bytes", ErrCVDocumentTooLarge, MaxCVTextBytes)
				}
			}
		}
	}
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
