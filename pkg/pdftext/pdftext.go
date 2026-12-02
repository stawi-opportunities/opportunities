// Package pdftext extracts the text of untrusted PDF documents in a
// resource-limited child process.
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
//
// Every binary that calls Extract must import this package (it does, by
// calling it): the package's init turns the re-executed binary into the
// child before main runs.
package pdftext

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
	"golang.org/x/sys/unix"
)

// Layout selects how page text is read.
type Layout int

const (
	// LayoutPlain is the library's plain text: content-stream order, with
	// line breaks only where the producer put them.
	LayoutPlain Layout = iota
	// LayoutRows groups text by its vertical position into rows, one line
	// per row, positioned by the text matrix (Tm) only: Word-produced PDFs
	// that split words across text objects read back as whole lines.
	LayoutRows
	// LayoutPositioned places every glyph through the full text state
	// (Td, TD, T*, Tm) and rebuilds lines from the positions, with a space
	// wherever glyphs are set apart: for producers (LibreOffice) that move
	// to a new line with Td, which LayoutRows reads as one row.
	LayoutPositioned
)

// Limits bound one extraction. Every limit is enforced on what is actually
// read, never only on sizes the document declares.
type Limits struct {
	// MaxFileBytes caps the raw document.
	MaxFileBytes int
	// MaxPages caps the declared page count.
	MaxPages int
	// MaxTextBytes caps the text the whole document may yield.
	MaxTextBytes int
	// Layout is how page text is read.
	Layout Layout
	// CPUSeconds is the child's RLIMIT_CPU (0: DefaultCPUSeconds).
	CPUSeconds int
	// WallClock caps the child's lifetime (0: ChildWallClock). Long
	// documents need more than a CV.
	WallClock time.Duration
}

func (l Limits) cpuSeconds() int {
	if l.CPUSeconds == 0 {
		return DefaultCPUSeconds
	}
	return l.CPUSeconds
}

func (l Limits) wallClock() time.Duration {
	if l.WallClock == 0 {
		return ChildWallClock
	}
	return l.WallClock
}

func (l Limits) valid() error {
	if l.MaxFileBytes <= 0 || l.MaxPages <= 0 || l.MaxTextBytes <= 0 {
		return fmt.Errorf("pdftext: limits must be positive: %+v", l)
	}
	if l.CPUSeconds < 0 || l.CPUSeconds > MaxCPUSecondsCeiling || l.WallClock < 0 || l.WallClock > MaxWallClockCeiling {
		return fmt.Errorf("pdftext: cpu or wall-clock limit outside the ceiling: %+v", l)
	}
	if l.MaxFileBytes > MaxFileBytesCeiling || l.MaxPages > MaxPagesCeiling || l.MaxTextBytes > MaxTextBytesCeiling {
		return fmt.Errorf("pdftext: limits over the ceiling: %+v", l)
	}
	if l.Layout != LayoutPlain && l.Layout != LayoutRows && l.Layout != LayoutPositioned {
		return fmt.Errorf("pdftext: unknown layout %d", l.Layout)
	}
	return nil
}

// Ceilings no caller may raise a limit past: the child's address-space and
// CPU budgets below are sized for documents within them.
const (
	MaxFileBytesCeiling = 25 << 20
	MaxPagesCeiling     = 1000
	MaxTextBytesCeiling = 16 << 20
	// MaxCPUSecondsCeiling and MaxWallClockCeiling bound the child's time.
	MaxCPUSecondsCeiling = 60
	MaxWallClockCeiling  = 120 * time.Second
)

const (
	// childEnv makes this binary act as the PDF child (see init); its
	// value carries the limits.
	childEnv = "OPPORTUNITIES_PDF_CHILD"

	// childAddressSpace is how much the child's address space may grow
	// past what it has mapped at start (RLIMIT_AS = start + this). The start
	// size depends on the binary (a cgo test binary maps far more than the
	// static service image), so an absolute limit would either be too loose
	// for one or kill the other before it parsed anything. Parsing a 300-page
	// text circular needs a few tens of MiB.
	childAddressSpace = 256 << 20
	// childGoMemLimit makes the child's GC work hard before the rlimit.
	childGoMemLimit = "160MiB"
	// DefaultCPUSeconds is the child's RLIMIT_CPU unless the limits say
	// otherwise. A CV takes a fraction of a second.
	DefaultCPUSeconds = 10
	// ChildWallClock is the default cap on a child's lifetime (blocked
	// off-CPU included). This is a process lifetime cap, not an I/O budget.
	ChildWallClock = 20 * time.Second
	// childConcurrency bounds simultaneous children in this process so that
	// concurrent callers cannot together exceed the pod's memory.
	childConcurrency = 2
	// childOOMScoreAdj makes a PDF child the cgroup OOM killer's first
	// choice.
	childOOMScoreAdj = 1000
	// maxChildStderr caps the error text read back from a child.
	maxChildStderr = 4 << 10
	// slotWait bounds how long a caller waits for a free child slot.
	slotWait = 30 * time.Second
	// pageBreak separates pages on the child's stdout.
	pageBreak = '\f'
)

// Child exit codes. Anything else (a fatal runtime error, a signal from
// an rlimit or the parent's kill) means the document hit a limit.
const (
	childOK        = 0
	childTooLarge  = 3
	childMalformed = 4
)

var (
	// ErrTooLarge reports a document whose raw or decoded size, page count
	// or text exceeds the limits, or that exhausted the child's resources.
	// Never retry it.
	ErrTooLarge = errors.New("pdftext: document exceeds limits")
	// ErrMalformed reports a document the library cannot read.
	ErrMalformed = errors.New("pdftext: malformed pdf")
	// ErrBusy reports that no child slot freed up in time (or the caller
	// gave up waiting). The document was not looked at; retry later.
	ErrBusy = errors.New("pdftext: every pdf parser is busy")
)

func init() {
	if v, ok := os.LookupEnv(childEnv); ok {
		os.Exit(runChild(v, os.Stdin, os.Stdout, os.Stderr))
	}
}

var slots = make(chan struct{}, childConcurrency)

// InUse is the number of child slots held right now.
func InUse() int { return len(slots) }

// Extract returns the text of each page of a PDF, parsed in a
// resource-limited child process. A document over a limit, or one that
// exhausts the child, returns ErrTooLarge; one the library cannot read
// returns ErrMalformed. Waiting for a child slot honours ctx and gives up
// after slotWait with ErrBusy; a cancelled ctx also kills a running child.
func Extract(ctx context.Context, data []byte, lim Limits) ([]string, error) {
	if err := lim.valid(); err != nil {
		return nil, err
	}
	if len(data) > lim.MaxFileBytes {
		return nil, fmt.Errorf("%w: pdf is %d bytes", ErrTooLarge, len(data))
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("pdftext: locate executable for pdf child: %w", err)
	}

	wait := time.NewTimer(slotWait)
	defer wait.Stop()
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", ErrBusy, ctx.Err())
	case <-wait.C:
		return nil, ErrBusy
	}
	defer func() { <-slots }()

	// The child's lifetime cap, inside the caller's context.
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, lim.wallClock())
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = childEnviron(lim)
	cmd.Stdin = bytes.NewReader(data)
	// Room for one page break per page past the text cap.
	stdout := &cappedBuffer{limit: lim.MaxTextBytes + lim.MaxPages}
	stderr := &cappedBuffer{limit: maxChildStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second

	runErr := cmd.Run()
	if stdout.overflow {
		return nil, fmt.Errorf("%w: pdf text exceeds %d bytes", ErrTooLarge, lim.MaxTextBytes)
	}
	if runErr == nil {
		return strings.Split(stdout.String(), string(pageBreak)), nil
	}
	if err := parent.Err(); err != nil {
		// The caller gave up: say nothing about the document.
		return nil, fmt.Errorf("pdftext: %w", err)
	}
	detail := strings.TrimSpace(stderr.String())
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		switch exitErr.ExitCode() {
		case childMalformed:
			return nil, fmt.Errorf("%w: %s", ErrMalformed, detail)
		case childTooLarge:
			return nil, fmt.Errorf("%w: %s", ErrTooLarge, detail)
		}
		// Killed by an rlimit or the wall clock, or a fatal runtime error.
		return nil, fmt.Errorf("%w: pdf parser exceeded its resource limits (%v): %s", ErrTooLarge, runErr, firstLine(detail))
	}
	return nil, fmt.Errorf("pdftext: run pdf child: %w", runErr)
}

// childEnviron is the child's whole environment: it must not inherit the
// service's secrets.
func childEnviron(lim Limits) []string {
	// MALLOC_ARENA_MAX keeps glibc (cgo builds) from reserving an arena
	// per thread inside the address-space budget.
	return []string{
		childEnv + "=" + encodeLimits(lim),
		"GOMAXPROCS=1", "GOMEMLIMIT=" + childGoMemLimit, "MALLOC_ARENA_MAX=1",
	}
}

func encodeLimits(l Limits) string {
	return fmt.Sprintf("%d,%d,%d,%d,%d", l.MaxFileBytes, l.MaxPages, l.MaxTextBytes, l.Layout, l.cpuSeconds())
}

func decodeLimits(s string) (Limits, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 5 {
		return Limits{}, fmt.Errorf("limits %q: want 5 fields", s)
	}
	n := make([]int, 5)
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil {
			return Limits{}, fmt.Errorf("limits %q: %w", s, err)
		}
		n[i] = v
	}
	l := Limits{MaxFileBytes: n[0], MaxPages: n[1], MaxTextBytes: n[2], Layout: Layout(n[3]), CPUSeconds: n[4]}
	return l, l.valid()
}

// runChild is the child process body: limit itself, read the PDF from
// stdin, write its pages' text to stdout separated by form feeds.
func runChild(rawLimits string, stdin io.Reader, stdout, stderr io.Writer) int {
	// If the pod's cgroup runs out of memory anyway, the kernel must kill
	// a parse, never the service: raise this process's OOM score to the
	// maximum (raising needs no privilege). Best effort: a missing /proc
	// leaves the rlimits as the guard.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte(strconv.Itoa(childOOMScoreAdj)), 0)

	lim, err := decodeLimits(rawLimits)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "pdf child: %v", err)
		return childMalformed
	}
	base, err := mappedBytes()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "read address space: %v", err)
		return childMalformed
	}
	limits := []struct {
		resource int
		value    uint64
	}{
		{unix.RLIMIT_AS, base + childAddressSpace},
		{unix.RLIMIT_CPU, uint64(lim.cpuSeconds())},
		{unix.RLIMIT_CORE, 0},
	}
	for _, l := range limits {
		if err := unix.Setrlimit(l.resource, &unix.Rlimit{Cur: l.value, Max: l.value}); err != nil {
			_, _ = fmt.Fprintf(stderr, "setrlimit: %v", err)
			return childMalformed
		}
	}

	data, err := io.ReadAll(io.LimitReader(stdin, int64(lim.MaxFileBytes)+1))
	if err != nil || len(data) > lim.MaxFileBytes {
		_, _ = fmt.Fprint(stderr, "pdf input exceeds the file cap")
		return childTooLarge
	}
	pages, err := pageTexts(data, lim)
	switch {
	case errors.Is(err, ErrTooLarge):
		_, _ = fmt.Fprint(stderr, err.Error())
		return childTooLarge
	case err != nil:
		_, _ = fmt.Fprint(stderr, err.Error())
		return childMalformed
	}
	for i, p := range pages {
		if i > 0 {
			_, _ = io.WriteString(stdout, string(pageBreak))
		}
		_, _ = io.WriteString(stdout, p)
	}
	return childOK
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

// pageTexts runs the PDF library. It must only run inside the child.
func pageTexts(data []byte, lim Limits) (pages []string, err error) {
	// Most malformed input panics inside the library.
	defer func() {
		if r := recover(); r != nil {
			pages, err = nil, fmt.Errorf("pdf library panic: %v", r)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open pdf: %w", err)
	}
	n := reader.NumPage()
	if n > lim.MaxPages {
		return nil, fmt.Errorf("%w: pdf has %d pages", ErrTooLarge, n)
	}
	total := 0
	fonts := make(map[string]*pdf.Font)
	for i := 1; i <= n; i++ {
		p := reader.Page(i)
		var text string
		switch {
		case p.V.IsNull():
			// A page the tree names but cannot resolve: keep its slot so
			// page numbers stay true.
		case lim.Layout == LayoutRows:
			text, err = rowText(p)
		case lim.Layout == LayoutPositioned:
			text, err = positionedText(p)
		default:
			text, err = plainText(p, fonts)
		}
		if err != nil {
			return nil, fmt.Errorf("read pdf text: %w", err)
		}
		text = strings.ReplaceAll(text, string(pageBreak), " ")
		total += len(text)
		if total > lim.MaxTextBytes {
			return nil, fmt.Errorf("%w: pdf text exceeds %d bytes", ErrTooLarge, lim.MaxTextBytes)
		}
		pages = append(pages, text)
	}
	return pages, nil
}

func plainText(p pdf.Page, fonts map[string]*pdf.Font) (string, error) {
	for _, name := range p.Fonts() {
		if _, ok := fonts[name]; !ok {
			f := p.Font(name)
			fonts[name] = &f
		}
	}
	return p.GetPlainText(fonts)
}

func rowText(p pdf.Page) (string, error) {
	rows, err := p.GetTextByRow()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, row := range rows {
		for _, w := range row.Content {
			b.WriteString(w.S)
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// positionedText rebuilds a page's lines from glyph positions: glyphs
// whose baselines lie within half a font size of each other form a line,
// read left to right, with a space where the gap between two glyphs is over
// a fifth of the font size.
func positionedText(p pdf.Page) (text string, err error) {
	// Content panics on some malformed streams (the rows and plain readers
	// recover inside the library).
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("pdf content: %v", r)
		}
	}()
	var glyphs []pdf.Text
	for _, t := range p.Content().Text {
		if t.S != "" {
			glyphs = append(glyphs, t)
		}
	}
	sort.SliceStable(glyphs, func(i, j int) bool { return glyphs[i].Y > glyphs[j].Y })
	var b strings.Builder
	for i := 0; i < len(glyphs); {
		j := i + 1
		for j < len(glyphs) && glyphs[i].Y-glyphs[j].Y <= math.Max(glyphs[i].FontSize*0.5, 2) {
			j++
		}
		line := glyphs[i:j]
		sort.SliceStable(line, func(a, c int) bool { return line[a].X < line[c].X })
		end, spaced := math.Inf(-1), true
		for _, t := range line {
			if !spaced && t.X-end > t.FontSize*0.2 && !strings.HasPrefix(t.S, " ") {
				b.WriteByte(' ')
			}
			b.WriteString(t.S)
			end = t.X + t.W
			spaced = strings.HasSuffix(t.S, " ")
		}
		b.WriteByte('\n')
		i = j
	}
	return b.String(), nil
}

// firstLine returns the first line of a child's stderr (a Go fatal error
// names its cause there) for the error message.
func firstLine(s string) string {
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
