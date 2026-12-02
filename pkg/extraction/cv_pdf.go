package extraction

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/pdftext"
)

// maxPDFPages caps the page count of a CV PDF.
const maxPDFPages = 100

// cvPDFLimits bound a CV PDF. The parse runs in pdftext's resource-limited
// child process: whatever the PDF does, it can take down only the child.
var cvPDFLimits = pdftext.Limits{
	MaxFileBytes: MaxCVFileBytes,
	MaxPages:     maxPDFPages,
	MaxTextBytes: MaxCVTextBytes,
	Layout:       pdftext.LayoutPlain,
}

// ErrPDFParserBusy reports that no PDF child slot freed up in time (or the
// caller gave up waiting). The document was not looked at; retry later.
var ErrPDFParserBusy = pdftext.ErrBusy

// ExtractTextFromPDF is ExtractTextFromPDFContext without a caller context.
func ExtractTextFromPDF(data []byte) (string, error) {
	return ExtractTextFromPDFContext(context.Background(), data)
}

// ExtractTextFromPDFContext extracts plain text from PDF file bytes in a
// resource-limited child process. A document that exhausts the child's
// limits returns ErrCVDocumentTooLarge. Waiting for a child slot honours
// ctx and gives up with ErrPDFParserBusy; a cancelled ctx also kills a
// running child.
func ExtractTextFromPDFContext(ctx context.Context, data []byte) (string, error) {
	pages, err := pdftext.Extract(ctx, data, cvPDFLimits)
	switch {
	case err == nil:
		return strings.Join(pages, ""), nil
	case errors.Is(err, pdftext.ErrTooLarge):
		return "", fmt.Errorf("%w: %w", ErrCVDocumentTooLarge, err)
	default:
		return "", fmt.Errorf("cv: %w", err)
	}
}
