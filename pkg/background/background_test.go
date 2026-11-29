package background_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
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

// No service may call frame.WithBackgroundConsumer directly: a second call
// silently drops the first loop (the worker's ingest drain and the crawler's
// overdue sweep were lost this way). Register loops with background.Option.
func TestNoDirectBackgroundConsumerRegistration(t *testing.T) {
	root := filepath.Join("..", "..")
	direct := regexp.MustCompile(`frame\.WithBackgroundConsumer\(`)
	var offenders []string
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
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			if filepath.ToSlash(filepath.Dir(path)) == filepath.ToSlash(filepath.Join(root, "pkg", "background")) {
				return nil
			}
			src, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if direct.Match(src) {
				offenders = append(offenders, path)
			}
			return nil
		})
		require.NoError(t, err)
	}
	require.Empty(t, offenders, "register background loops with background.Option, once per service")
}
