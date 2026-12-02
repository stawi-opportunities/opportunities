package extraction

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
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
	// pdfChildAddressSpace is how much the child's address space may grow
	// past what it has mapped at start (RLIMIT_AS = start + this). The start
	// size depends on the binary (a cgo test binary maps far more than the
	// static service image), so an absolute limit would either be too loose
	// for one or kill the other before it parsed anything. Parsing a 10 MiB
	// PDF that is a real CV needs well under 100 MiB.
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
	// pdfChildOOMScoreAdj makes a PDF child the cgroup OOM killer's first
	// choice.
	pdfChildOOMScoreAdj = 1000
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

// pdfSlotWait bounds how long a caller waits for a free child slot.
const pdfSlotWait = 30 * time.Second

// ErrPDFParserBusy reports that no PDF child slot freed up in time (or the
// caller gave up waiting). The document was not looked at; retry later.
var ErrPDFParserBusy = errors.New("cv: every pdf parser is busy")

// ExtractTextFromPDF is ExtractTextFromPDFContext without a caller context.
func ExtractTextFromPDF(data []byte) (string, error) {
	return ExtractTextFromPDFContext(context.Background(), data)
}

// ExtractTextFromPDFContext extracts plain text from PDF file bytes in a
// resource-limited child process. A document that exhausts the child's
// limits returns ErrCVDocumentTooLarge. Waiting for a child slot honours
// ctx and gives up after pdfSlotWait with ErrPDFParserBusy; a cancelled
// ctx also kills a running child.
func ExtractTextFromPDFContext(ctx context.Context, data []byte) (string, error) {
	if len(data) > MaxCVFileBytes {
		return "", fmt.Errorf("%w: pdf is %d bytes", ErrCVDocumentTooLarge, len(data))
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cv: locate executable for pdf child: %w", err)
	}

	wait := time.NewTimer(pdfSlotWait)
	defer wait.Stop()
	select {
	case pdfChildSlots <- struct{}{}:
	case <-ctx.Done():
		return "", fmt.Errorf("%w: %w", ErrPDFParserBusy, ctx.Err())
	case <-wait.C:
		return "", ErrPDFParserBusy
	}
	defer func() { <-pdfChildSlots }()

	// The child's lifetime cap, inside the caller's context.
	ctx, cancel := context.WithTimeout(ctx, pdfChildWallClock)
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
		return "", fmt.Errorf("%w: pdf parser exceeded its resource limits (%v): %s", ErrCVDocumentTooLarge, runErr, lastLine(detail))
	}
	return "", fmt.Errorf("cv: run pdf child: %w", runErr)
}

// pdfChildEnviron is the child's whole environment: it must not inherit
// the service's secrets.
func pdfChildEnviron() []string {
	// MALLOC_ARENA_MAX keeps glibc (cgo builds) from reserving an arena
	// per thread inside the address-space budget.
	return []string{pdfChildEnv + "=1", "GOMAXPROCS=1", "GOMEMLIMIT=" + pdfChildGoMemLimit, "MALLOC_ARENA_MAX=1"}
}

// runPDFChild is the child process body: limit itself, read the PDF from
// stdin, write its text to stdout.
func runPDFChild(stdin io.Reader, stdout, stderr io.Writer) int {
	// If the pod's cgroup runs out of memory anyway, the kernel must kill
	// a parse, never the service: raise this process's OOM score to the
	// maximum (raising needs no privilege). Best effort: a missing /proc
	// leaves the rlimits as the guard.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte(strconv.Itoa(pdfChildOOMScoreAdj)), 0)

	base, err := mappedBytes()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "read address space: %v", err)
		return pdfChildMalformed
	}
	limits := []struct {
		resource int
		value    uint64
	}{
		{unix.RLIMIT_AS, base + pdfChildAddressSpace},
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

// mappedBytes is this process's current virtual size (VmSize).
func mappedBytes() (uint64, error) {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmSize:"); ok {
			kb, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("parse VmSize %q: %w", rest, err)
			}
			return kb << 10, nil
		}
	}
	return 0, errors.New("VmSize not in /proc/self/status")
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

// lastLine returns the first line of a child's stderr (a Go fatal error
// names its cause there) for the error message.
func lastLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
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
