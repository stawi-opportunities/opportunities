package background_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v2"
	"github.com/pitabwire/frame/v2/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/background"
)

// startedLoop returns a loop that closes started when it begins and blocks
// until ctx is cancelled.
func startedLoop(name string) (background.Loop, <-chan struct{}) {
	started := make(chan struct{})
	var once sync.Once
	return background.Loop{Name: name, Run: func(ctx context.Context) error {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return ctx.Err()
	}}, started
}

func waitStarted(t *testing.T, name string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("loop %q never started", name)
	}
}

func TestConsumer_RunsEveryLoopUntilCancelled(t *testing.T) {
	a, aStarted := startedLoop("a")
	b, bStarted := startedLoop("b")
	c, cStarted := startedLoop("c")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- background.Consumer(a, b, c)(ctx) }()

	waitStarted(t, "a", aStarted)
	waitStarted(t, "b", bStarted)
	waitStarted(t, "c", cStarted)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err, "a shutdown cancel is a clean exit")
	case <-time.After(5 * time.Second):
		t.Fatal("Consumer did not return after cancel")
	}
}

func TestConsumer_FailingLoopStopsTheOthersAndIsReturned(t *testing.T) {
	boom := errors.New("boom")
	survivor, started := startedLoop("survivor")
	failing := background.Loop{Name: "failing", Run: func(ctx context.Context) error {
		<-started
		return boom
	}}

	err := background.Consumer(survivor, failing)(context.Background())
	require.ErrorIs(t, err, boom)
	require.Contains(t, err.Error(), "failing")
}

// M2: a panicking loop must not crash the process; it is returned as an
// error so Frame stops the service gracefully, and the other loops stop.
func TestConsumer_PanickingLoopIsReturnedAsAnError(t *testing.T) {
	survivor, started := startedLoop("survivor")
	panicking := background.Loop{Name: "panicking", Run: func(context.Context) error {
		<-started
		panic("boom")
	}}

	err := background.Consumer(survivor, panicking)(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "panicking")
	require.Contains(t, err.Error(), "boom")
}

func TestConsumer_FinishedLoopDoesNotStopTheOthers(t *testing.T) {
	oneShot := background.Loop{Name: "one-shot", Run: func(context.Context) error { return nil }}
	long, longStarted := startedLoop("long")
	stillRunning := make(chan struct{})
	watcher := background.Loop{Name: "watcher", Run: func(ctx context.Context) error {
		<-longStarted
		select {
		case <-time.After(100 * time.Millisecond):
			close(stillRunning)
		case <-ctx.Done():
		}
		<-ctx.Done()
		return nil
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- background.Consumer(oneShot, long, watcher)(ctx) }()

	select {
	case <-stillRunning:
	case err := <-done:
		t.Fatalf("Consumer returned %v after a loop finished cleanly", err)
	case <-time.After(5 * time.Second):
		t.Fatal("watcher never observed the long loop still running")
	}
	cancel()
	require.NoError(t, <-done)
}

func TestNamesAndOption_SkipLoopsWithoutRun(t *testing.T) {
	a, _ := startedLoop("a")
	require.Equal(t, []string{"a"}, background.Names(a, background.Loop{Name: "disabled"}))
	require.NotNil(t, background.Option())
}

func newFrameService(t *testing.T, opts ...frame.Option) (context.Context, *frame.Service) {
	t.Helper()
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	opts = append([]frame.Option{frame.WithName("background-test"), frametests.WithNoopDriver()}, opts...)
	ctx, svc := frame.NewServiceWithContext(ctx, opts...)
	t.Cleanup(func() { svc.Stop(ctx) })
	return ctx, svc
}

// The registered loops must all start under a real Frame service.
func TestOption_FrameStartsEveryLoop(t *testing.T) {
	a, aStarted := startedLoop("a")
	b, bStarted := startedLoop("b")
	ctx, svc := newFrameService(t, background.Option(a, b))

	go func() { _ = svc.Run(ctx, "") }()

	waitStarted(t, "a", aStarted)
	waitStarted(t, "b", bStarted)
}

// Documents the Frame behaviour this package exists for: a second
// WithBackgroundConsumer replaces the first. If Frame starts running both,
// this test fails and the workaround can be revisited.
func TestFrame_KeepsOnlyTheLastBackgroundConsumer(t *testing.T) {
	first, firstStarted := startedLoop("first")
	last, lastStarted := startedLoop("last")
	ctx, svc := newFrameService(t,
		frame.WithBackgroundConsumer(first.Run),
		frame.WithBackgroundConsumer(last.Run),
	)

	go func() { _ = svc.Run(ctx, "") }()

	waitStarted(t, "last", lastStarted)
	select {
	case <-firstStarted:
		t.Fatal("Frame ran both background consumers; pkg/background may no longer be needed")
	case <-time.After(300 * time.Millisecond):
	}
}

const (
	frameImport      = "github.com/pitabwire/frame/v2"
	backgroundImport = "github.com/stawi-opportunities/opportunities/pkg/background"
)

// registrations counts, in one Go source file, direct
// frame.WithBackgroundConsumer calls and background.Option calls, resolving
// whatever name (alias, dot import) the file imports those packages under.
func registrations(t *testing.T, path string, src []byte) (direct, options int) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	require.NoError(t, err, path)
	names := map[string]string{} // local name -> import path
	dot := map[string]bool{}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if p != frameImport && p != backgroundImport {
			continue
		}
		name := filepath.Base(p)
		if p == frameImport {
			name = "frame"
		}
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "." {
			dot[p] = true
			continue
		}
		names[name] = p
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var pkg, fn string
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			id, ok := fun.X.(*ast.Ident)
			if !ok {
				return true
			}
			pkg, fn = names[id.Name], fun.Sel.Name
		case *ast.Ident:
			fn = fun.Name
			switch {
			case dot[frameImport] && fn == "WithBackgroundConsumer":
				pkg = frameImport
			case dot[backgroundImport] && fn == "Option":
				pkg = backgroundImport
			}
		}
		switch {
		case pkg == frameImport && fn == "WithBackgroundConsumer":
			direct++
		case pkg == backgroundImport && fn == "Option":
			options++
		}
		return true
	})
	return direct, options
}

func TestRegistrations_SeesAliasedAndDotImports(t *testing.T) {
	cases := []struct {
		name                 string
		src                  string
		wantDirect, wantOpts int
	}{
		{name: "plain", src: `package p
import "github.com/pitabwire/frame/v2"
var _ = frame.WithBackgroundConsumer(nil)`, wantDirect: 1},
		{name: "aliased", src: `package p
import fr "github.com/pitabwire/frame/v2"
var _ = fr.WithBackgroundConsumer(nil)`, wantDirect: 1},
		{name: "dot import", src: `package p
import . "github.com/pitabwire/frame/v2"
var _ = WithBackgroundConsumer(nil)`, wantDirect: 1},
		{name: "two options, one aliased", src: `package p
import (
	"github.com/stawi-opportunities/opportunities/pkg/background"
	bg "github.com/stawi-opportunities/opportunities/pkg/background"
)
var _, _ = background.Option(), bg.Option()`, wantOpts: 2},
		{name: "unrelated package with the same selector", src: `package p
import frame "example.com/other"
var _ = frame.WithBackgroundConsumer(nil)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			direct, opts := registrations(t, "x.go", []byte(tc.src))
			require.Equal(t, tc.wantDirect, direct)
			require.Equal(t, tc.wantOpts, opts)
		})
	}
}

// No service may call frame.WithBackgroundConsumer directly (under any
// import name): a second call silently drops the first loop (the worker's
// ingest drain and the crawler's overdue sweep were lost this way). Each
// service registers its loops with exactly one background.Option.
func TestNoDirectBackgroundConsumerRegistration(t *testing.T) {
	root := filepath.Join("..", "..")
	self := filepath.Join(root, "pkg", "background")
	var offenders []string
	optionsPerPackage := map[string]int{}
	for _, dir := range []string{"apps", "cmd", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || filepath.Dir(path) == self {
				return nil
			}
			src, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			direct, opts := registrations(t, path, src)
			if direct > 0 {
				offenders = append(offenders, path)
			}
			optionsPerPackage[filepath.Dir(path)] += opts
			return nil
		})
		require.NoError(t, err)
	}
	require.Empty(t, offenders, "register background loops with background.Option, once per service")
	for pkg, n := range optionsPerPackage {
		require.LessOrEqual(t, n, 1, "%s calls background.Option %d times; a later call replaces the earlier loops", pkg, n)
	}
	require.NotZero(t, optionsPerPackage[filepath.Join(root, "apps", "worker", "cmd")], "the scan must see the service mains")
}
