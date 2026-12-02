package pdftext

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// pdfObj is one indirect object body (without "n 0 obj"/"endobj").
type pdfObj string

// buildPDF lays out objects 1..n with a correct xref table.
func buildPDF(objs []pdfObj) []byte {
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
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func flateStream(t *testing.T, content string) pdfObj {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	_, err := zw.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return pdfObj(fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", buf.Len(), buf.Bytes()))
}

// pagesPDF builds a document with one page per content string; each
// content is drawn as one text line per "\n"-separated line, top down.
func pagesPDF(t *testing.T, contents ...string) []byte {
	t.Helper()
	n := len(contents)
	// 1 catalog, 2 pages, 3 font, then (page, content) pairs.
	objs := []pdfObj{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	kids := make([]string, 0, n)
	for i, c := range contents {
		pageObj, contentObj := 4+2*i, 5+2*i
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObj))
		var ops strings.Builder
		for j, line := range strings.Split(c, "\n") {
			fmt.Fprintf(&ops, "BT /F1 12 Tf 1 0 0 1 72 %d Tm (%s) Tj ET\n", 712-20*j, line)
		}
		objs = append(objs,
			pdfObj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", contentObj)),
			flateStream(t, ops.String()))
	}
	objs[1] = pdfObj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	return buildPDF(objs)
}

var testLimits = Limits{MaxFileBytes: 1 << 20, MaxPages: 10, MaxTextBytes: 64 << 10, Layout: LayoutRows, CPUSeconds: DefaultCPUSeconds}

func TestExtract_ReturnsOneTextPerPage(t *testing.T) {
	for _, layout := range []Layout{LayoutPlain, LayoutRows, LayoutPositioned} {
		t.Run(fmt.Sprintf("layout %d", layout), func(t *testing.T) {
			lim := testLimits
			lim.Layout = layout
			doc := pagesPDF(t, "POST 1/01 : CLERK", "SALARY : R1", "CLOSING DATE : 1 May 2026")

			pages, err := Extract(context.Background(), doc, lim)

			require.NoError(t, err)
			require.Len(t, pages, 3)
			require.Contains(t, pages[0], "POST 1/01 : CLERK")
			require.Contains(t, pages[1], "SALARY : R1")
			require.Contains(t, pages[2], "CLOSING DATE : 1 May 2026")
		})
	}
}

func TestExtract_RowsLayoutKeepsLines(t *testing.T) {
	doc := pagesPDF(t, "FIRST LINE\nSECOND LINE")

	pages, err := Extract(context.Background(), doc, testLimits)

	require.NoError(t, err)
	require.Len(t, pages, 1)
	lines := strings.Split(strings.TrimSpace(pages[0]), "\n")
	require.Equal(t, []string{"FIRST LINE", "SECOND LINE"}, lines)
}

// LibreOffice moves to the next line with Td inside one text object: the
// rows reader sees one row, the positioned reader the real lines and the
// gap between two words set apart.
func TestExtract_PositionedLayoutFollowsTd(t *testing.T) {
	objs := []pdfObj{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 5 0 R /Resources << /Font << /F1 3 0 R >> >> >>",
		flateStream(t, "BT /F1 12 Tf 72 712 Td (Post:) Tj 60 0 Td (Clerk) Tj -60 -20 Td (Salary:) Tj 60 0 Td (U4) Tj ET"),
	}
	doc := buildPDF(objs)
	lim := testLimits

	lim.Layout = LayoutRows
	rows, err := Extract(context.Background(), doc, lim)
	require.NoError(t, err)
	lim.Layout = LayoutPositioned
	positioned, err := Extract(context.Background(), doc, lim)
	require.NoError(t, err)

	require.Len(t, strings.Split(strings.TrimSpace(rows[0]), "\n"), 1, "rows reads one row: %q", rows[0])
	require.Equal(t, []string{"Post: Clerk", "Salary: U4"}, strings.Split(strings.TrimSpace(positioned[0]), "\n"))
}

func TestExtract_EnforcesLimits(t *testing.T) {
	cases := []struct {
		name string
		lim  func(Limits) Limits
		doc  func(t *testing.T) []byte
	}{
		{
			name: "file over the cap",
			lim:  func(l Limits) Limits { l.MaxFileBytes = 100; return l },
			doc:  func(t *testing.T) []byte { return pagesPDF(t, "x") },
		},
		{
			name: "pages over the cap",
			lim:  func(l Limits) Limits { l.MaxPages = 2; return l },
			doc:  func(t *testing.T) []byte { return pagesPDF(t, "a", "b", "c") },
		},
		{
			name: "text over the cap",
			lim:  func(l Limits) Limits { l.MaxTextBytes = 10; return l },
			doc:  func(t *testing.T) []byte { return pagesPDF(t, strings.Repeat("A", 200)) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Extract(context.Background(), tc.doc(t), tc.lim(testLimits))

			require.ErrorIs(t, err, ErrTooLarge)
		})
	}
}

func TestExtract_RejectsInvalidLimits(t *testing.T) {
	cases := map[string]Limits{
		"zero":              {},
		"over ceiling":      {MaxFileBytes: MaxFileBytesCeiling + 1, MaxPages: 1, MaxTextBytes: 1},
		"cpu over ceiling":  {MaxFileBytes: 1, MaxPages: 1, MaxTextBytes: 1, CPUSeconds: MaxCPUSecondsCeiling + 1},
		"wall over ceiling": {MaxFileBytes: 1, MaxPages: 1, MaxTextBytes: 1, WallClock: MaxWallClockCeiling + time.Second},
		"unknown layout":    {MaxFileBytes: 1, MaxPages: 1, MaxTextBytes: 1, Layout: Layout(9)},
	}
	for name, lim := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Extract(context.Background(), []byte("%PDF-1.4"), lim)

			require.Error(t, err)
			require.NotErrorIs(t, err, ErrTooLarge)
		})
	}
}

func TestExtract_MalformedIsTyped(t *testing.T) {
	_, err := Extract(context.Background(), []byte("%PDF-1.4\nthis is not a pdf"), testLimits)

	require.ErrorIs(t, err, ErrMalformed)
}

// A page tree whose kid is itself loops the library forever: the child
// must be killed and the call return in bounded time.
func TestExtract_CyclicPageTreeIsBounded(t *testing.T) {
	doc := buildPDF([]pdfObj{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [2 0 R] /Count 1 >>",
	})
	start := time.Now()

	_, err := Extract(context.Background(), doc, testLimits)

	require.ErrorIs(t, err, ErrTooLarge)
	require.Less(t, time.Since(start), ChildWallClock+5*time.Second)
}

func TestExtract_CancelledCallerIsNotBlamedOnTheDocument(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Extract(ctx, pagesPDF(t, "x"), testLimits)

	require.Error(t, err)
	require.NotErrorIs(t, err, ErrTooLarge)
	require.ErrorIs(t, err, context.Canceled)
}

func TestChildEnviron_InheritsNothing(t *testing.T) {
	t.Setenv("INFERENCE_API_KEY", "must-not-leak")

	env := childEnviron(testLimits)

	require.Equal(t, []string{
		childEnv + "=" + encodeLimits(testLimits),
		"GOMAXPROCS=1", "GOMEMLIMIT=" + childGoMemLimit, "MALLOC_ARENA_MAX=1",
	}, env)
}

func TestDecodeLimits_RoundTripsAndRejectsGarbage(t *testing.T) {
	got, err := decodeLimits(encodeLimits(testLimits))
	require.NoError(t, err)
	require.Equal(t, testLimits, got)

	for _, bad := range []string{"", "1,2,3,0", "a,b,c,d,e", "0,1,1,0,10", "1,1,1,7,10", "1,1,1,0,61", "1,1,1,0,-1"} {
		_, err := decodeLimits(bad)
		require.Error(t, err, bad)
	}
}

// A caller waiting for a child slot can give up: the wait honours its
// context instead of blocking.
func TestExtract_SlotWaitHonoursContext(t *testing.T) {
	for range childConcurrency {
		slots <- struct{}{}
	}
	defer func() {
		for range childConcurrency {
			<-slots
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()

	_, err := Extract(ctx, pagesPDF(t, "x"), testLimits)

	require.ErrorIs(t, err, ErrBusy)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 2*time.Second)
}

func TestExtract_ConcurrentCallsAreBounded(t *testing.T) {
	doc := pagesPDF(t, "Jane Doe")
	const callers = 8
	errs := make(chan error, callers)
	for range callers {
		go func() {
			pages, err := Extract(context.Background(), doc, testLimits)
			if err == nil && (len(pages) != 1 || !strings.Contains(pages[0], "Jane Doe")) {
				err = fmt.Errorf("unexpected pages %q", pages)
			}
			errs <- err
		}()
	}
	for range callers {
		require.NoError(t, <-errs)
	}
	require.Zero(t, InUse(), "every child slot is released")
}

// The child must be the OOM killer's first choice, ahead of the service.
func TestChild_RaisesItsOOMScore(t *testing.T) {
	if _, err := os.Stat("/proc/self/oom_score_adj"); err != nil {
		t.Skip("no /proc/self/oom_score_adj on this platform")
	}
	var out, errb bytes.Buffer
	// Run the child body in a subprocess: it changes process-wide limits.
	cmd := exec.Command(os.Args[0], "-test.run=^TestChild_HelperReportsOOMScore$")
	cmd.Env = append(os.Environ(), "PDF_CHILD_OOM_HELPER=1")
	cmd.Stdin = bytes.NewReader(pagesPDF(t, "ok"))
	cmd.Stdout, cmd.Stderr = &out, &errb
	require.NoError(t, cmd.Run(), errb.String())
	require.Contains(t, out.String(), "exit=0 oom_score_adj=1000")
}

func TestChild_HelperReportsOOMScore(t *testing.T) {
	if os.Getenv("PDF_CHILD_OOM_HELPER") != "1" {
		t.Skip("helper for TestChild_RaisesItsOOMScore")
	}
	var text, errb bytes.Buffer
	code := runChild(encodeLimits(testLimits), os.Stdin, &text, &errb)
	adj, err := os.ReadFile("/proc/self/oom_score_adj")
	require.NoError(t, err)
	fmt.Printf("exit=%d oom_score_adj=%s\n", code, strings.TrimSpace(string(adj)))
}
