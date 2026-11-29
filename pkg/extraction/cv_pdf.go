package extraction

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
	"golang.org/x/sys/unix"
)

// PDF parsing runs in a child process.
//
// github.com/ledongthuc/pdf trusts attacker-chosen numbers throughout: xref
// subsection starts, /Size, /W, /Index, /Columns, ObjStm /N and cmap
// bfchar counts all size allocations, operand stacks and array nesting are
// unbounded, and cyclic /Prev, /Kids or /Parent references loop forever.
// Some of those end in a fatal runtime error (out of memory, stack
// exhaustion) that recover cannot catch, so no in-process check can make
// the library safe. The child re-executes this binary under an address
// space and CPU rlimit, and the parent kills it after a wall-clock limit.
// Whatever the PDF does, it can take down only the child.
const (
	// pdfChildEnv makes this binary act as the PDF child (see init).
	pdfChildEnv = "OPPORTUNITIES_CV_PDF_CHILD"

	// maxPDFPages caps the page count of a CV PDF.
	maxPDFPages = 100
	// pdfChildAddressSpace is the child's RLIMIT_AS. Parsing a 10 MiB PDF
	// that is a real CV needs well under 100 MiB.
	pdfChildAddressSpace = 256 << 20
	// pdfChildGoMemLimit makes the child's GC work hard before the rlimit.
	pdfChildGoMemLimit = "160MiB"
	// pdfChildCPUSeconds is the child's RLIMIT_CPU.
	pdfChildCPUSeconds = 10
	// pdfChildWallClock bounds a child blocked off-CPU. This is a process
	// lifetime cap, not an I/O budget.
	pdfChildWallClock = 20 * time.Second
	// pdfChildConcurrency bounds simultaneous children so that concurrent
	// uploads cannot together exceed the pod's memory.
	pdfChildConcurrency = 2
	// maxPDFChildStderr caps the error text read back from a child.
	maxPDFChildStderr = 4 << 10
)

// Child exit codes. Anything else (a fatal runtime error, a signal from
// an rlimit or the parent's kill) means the document hit a limit.
const (
	pdfChildOK        = 0
	pdfChildTooLarge  = 3
	pdfChildMalformed = 4
)

func init() {
	if os.Getenv(pdfChildEnv) == "1" {
		os.Exit(runPDFChild(os.Stdin, os.Stdout, os.Stderr))
	}
}

var pdfChildSlots = make(chan struct{}, pdfChildConcurrency)

// ExtractTextFromPDF extracts plain text from PDF file bytes in a
// resource-limited child process. A document that exhausts the child's
// limits returns ErrCVDocumentTooLarge.
func ExtractTextFromPDF(data []byte) (string, error) {
	if len(data) > MaxCVFileBytes {
		return "", fmt.Errorf("%w: pdf is %d bytes", ErrCVDocumentTooLarge, len(data))
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cv: locate executable for pdf child: %w", err)
	}

	pdfChildSlots <- struct{}{}
	defer func() { <-pdfChildSlots }()

	ctx, cancel := context.WithTimeout(context.Background(), pdfChildWallClock)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = pdfChildEnviron()
	cmd.Stdin = bytes.NewReader(data)
	stdout := &cappedBuffer{limit: MaxCVTextBytes}
	stderr := &cappedBuffer{limit: maxPDFChildStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second

	runErr := cmd.Run()
	if stdout.overflow {
		return "", fmt.Errorf("%w: pdf text exceeds %d bytes", ErrCVDocumentTooLarge, MaxCVTextBytes)
	}
	if runErr == nil {
		return stdout.String(), nil
	}
	detail := strings.TrimSpace(stderr.String())
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		switch exitErr.ExitCode() {
		case pdfChildMalformed:
			return "", fmt.Errorf("cv: malformed pdf: %s", detail)
		case pdfChildTooLarge:
			return "", fmt.Errorf("%w: %s", ErrCVDocumentTooLarge, detail)
		}
		// Killed by an rlimit or the wall clock, or a fatal runtime error.
		return "", fmt.Errorf("%w: pdf parser exceeded its resource limits (%v)", ErrCVDocumentTooLarge, runErr)
	}
	return "", fmt.Errorf("cv: run pdf child: %w", runErr)
}

// pdfChildEnviron is the child's whole environment: it must not inherit
// the service's secrets.
func pdfChildEnviron() []string {
	return []string{pdfChildEnv + "=1", "GOMAXPROCS=1", "GOMEMLIMIT=" + pdfChildGoMemLimit}
}

// runPDFChild is the child process body: limit itself, read the PDF from
// stdin, write its text to stdout.
func runPDFChild(stdin io.Reader, stdout, stderr io.Writer) int {
	limits := []struct {
		resource int
		value    uint64
	}{
		{unix.RLIMIT_AS, pdfChildAddressSpace},
		{unix.RLIMIT_CPU, pdfChildCPUSeconds},
		{unix.RLIMIT_CORE, 0},
	}
	for _, l := range limits {
		if err := unix.Setrlimit(l.resource, &unix.Rlimit{Cur: l.value, Max: l.value}); err != nil {
			_, _ = fmt.Fprintf(stderr, "setrlimit: %v", err)
			return pdfChildMalformed
		}
	}

	data, err := io.ReadAll(io.LimitReader(stdin, MaxCVFileBytes+1))
	if err != nil || len(data) > MaxCVFileBytes {
		_, _ = fmt.Fprint(stderr, "pdf input exceeds the file cap")
		return pdfChildTooLarge
	}
	text, err := pdfText(data)
	switch {
	case errors.Is(err, ErrCVDocumentTooLarge):
		_, _ = fmt.Fprint(stderr, err.Error())
		return pdfChildTooLarge
	case err != nil:
		_, _ = fmt.Fprint(stderr, err.Error())
		return pdfChildMalformed
	}
	_, _ = io.WriteString(stdout, text)
	return pdfChildOK
}

// pdfText runs the PDF library. It must only run inside the child.
func pdfText(data []byte) (text string, err error) {
	// Most malformed input panics inside the library.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("pdf library panic: %v", r)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("open pdf: %w", err)
	}
	pages := reader.NumPage()
	if pages > maxPDFPages {
		return "", fmt.Errorf("%w: pdf has %d pages", ErrCVDocumentTooLarge, pages)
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
			return "", fmt.Errorf("read pdf text: %w", err)
		}
		b.WriteString(pageText)
		if b.Len() > MaxCVTextBytes {
			return "", fmt.Errorf("%w: pdf text exceeds %d bytes", ErrCVDocumentTooLarge, MaxCVTextBytes)
		}
	}
	return b.String(), nil
}

// cappedBuffer keeps at most limit bytes and records an overflow; writes
// past the limit are discarded so the child never blocks on a full pipe.
type cappedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.limit - c.Len(); len(p) > room {
		c.overflow = true
		if room > 0 {
			c.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return c.Buffer.Write(p)
}
