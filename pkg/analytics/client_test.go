package analytics

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/background"
)

// startLoop runs the client's background loop under a cancellable context and
// waits for it to start, so tests exercise the same registration shape as a
// Frame service. The loop is stopped on test cleanup.
func startLoop(t *testing.T, c *Client) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- background.Consumer(c.Loop())(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for {
		c.mu.Lock()
		running := c.loopRunning
		c.mu.Unlock()
		if running {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("analytics flusher loop did not start")
		}
		time.Sleep(time.Millisecond)
	}
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("analytics loop returned error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("analytics loop did not stop after context cancellation")
		}
	})
}

func TestClient_Send_batchesAndFlushes(t *testing.T) {
	var (
		mu       sync.Mutex
		received []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch []map[string]any
		_ = json.Unmarshal(body, &batch)
		mu.Lock()
		received = append(received, batch...)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := New(Config{
		BaseURL:       srv.URL,
		Org:           "default",
		MaxBatchSize:  3,
		FlushInterval: 50 * time.Millisecond,
	})
	startLoop(t, c)
	defer func() { _ = c.Close(context.Background()) }()

	for i := 0; i < 5; i++ {
		c.Send(context.Background(), "test_stream", map[string]any{"i": i})
	}

	// Wait for both the size-triggered flush (first 3) and the timer
	// flush for the remaining 2.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := len(received)
		mu.Unlock()
		if got >= 5 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 5 {
		t.Errorf("expected 5 events, got %d", len(received))
	}
	for _, e := range received {
		if _, ok := e["_timestamp"]; !ok {
			t.Errorf("event missing auto-stamped _timestamp: %+v", e)
		}
	}
}

func TestClient_Send_nilIsNoop(t *testing.T) {
	// Should not panic.
	var c *Client
	c.Send(context.Background(), "x", map[string]any{"a": 1})
	_ = c.Close(context.Background())
}

func TestNew_emptyURLReturnsNil(t *testing.T) {
	if c := New(Config{BaseURL: ""}); c != nil {
		t.Error("expected nil client when BaseURL empty")
	}
}

// After Close, any buffered events must still reach the server.
func TestClient_Close_drainsPending(t *testing.T) {
	var (
		mu       sync.Mutex
		received []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch []map[string]any
		_ = json.Unmarshal(body, &batch)
		mu.Lock()
		received = append(received, batch...)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// MaxBatchSize=100 + long FlushInterval → nothing auto-flushes before Close.
	c := New(Config{BaseURL: srv.URL, MaxBatchSize: 100, FlushInterval: 1 * time.Hour})
	for i := 0; i < 3; i++ {
		c.Send(context.Background(), "drain_test", map[string]any{"i": i})
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("Close returned err: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 3 {
		t.Errorf("drain landed %d events, want 3", len(received))
	}
}

// flush is private but we observe its error path: a 500 from the server
// should surface via the returned Close error.
func TestClient_flush_propagatesHTTPFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, MaxBatchSize: 100, FlushInterval: 1 * time.Hour})
	c.Send(context.Background(), "fail_stream", map[string]any{"x": 1})

	err := c.Close(context.Background())
	if err == nil {
		t.Fatal("expected error from failing flush on Close, got nil")
	}
}

// Every received event should carry a numeric _timestamp stamped by the
// client when the caller didn't supply one.
func TestSend_autoStampsTimestamp(t *testing.T) {
	var (
		mu       sync.Mutex
		received []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch []map[string]any
		_ = json.Unmarshal(body, &batch)
		mu.Lock()
		received = append(received, batch...)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, MaxBatchSize: 100, FlushInterval: 1 * time.Hour})
	c.Send(context.Background(), "stamp_test", map[string]any{"k": "v"})
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 {
		t.Fatalf("received %d events, want 1", len(received))
	}
	ts, ok := received[0]["_timestamp"]
	if !ok {
		t.Fatalf("event missing _timestamp: %+v", received[0])
	}
	// JSON decodes numeric into float64.
	f, isNum := ts.(float64)
	if !isNum {
		t.Fatalf("_timestamp %T not numeric (%v)", ts, ts)
	}
	if f <= 0 {
		t.Errorf("_timestamp = %v, want > 0", f)
	}
}

// A caller-provided _timestamp must be preserved verbatim.
func TestSend_preservesCallerTimestamp(t *testing.T) {
	var (
		mu       sync.Mutex
		received []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch []map[string]any
		_ = json.Unmarshal(body, &batch)
		mu.Lock()
		received = append(received, batch...)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	const fixedTS int64 = 1700000000000000
	c := New(Config{BaseURL: srv.URL, MaxBatchSize: 100, FlushInterval: 1 * time.Hour})
	c.Send(context.Background(), "preserve_test", map[string]any{"_timestamp": fixedTS, "k": "v"})
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 {
		t.Fatalf("received %d events, want 1", len(received))
	}
	ts, _ := received[0]["_timestamp"].(float64)
	if int64(ts) != fixedTS {
		t.Errorf("caller-supplied _timestamp overwritten: got %v, want %d", ts, fixedTS)
	}
}

func TestClient_Send_streamsIsolated(t *testing.T) {
	var (
		mu      sync.Mutex
		perPath = map[string]int{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch []map[string]any
		_ = json.Unmarshal(body, &batch)
		mu.Lock()
		perPath[r.URL.Path] += len(batch)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, MaxBatchSize: 100, FlushInterval: 30 * time.Millisecond})
	startLoop(t, c)
	defer func() { _ = c.Close(context.Background()) }()

	c.Send(context.Background(), "stream_a", map[string]any{"x": 1})
	c.Send(context.Background(), "stream_b", map[string]any{"x": 2})
	c.Send(context.Background(), "stream_a", map[string]any{"x": 3})

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		a, b := perPath["/api/default/stream_a/_json"], perPath["/api/default/stream_b/_json"]
		mu.Unlock()
		if a == 2 && b == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Errorf("per-stream routing failed: %+v", perPath)
}

// collector is an ingest server that records every event it receives.
type collector struct {
	mu       sync.Mutex
	received []map[string]any
	srv      *httptest.Server
}

func newCollector(t *testing.T) *collector {
	t.Helper()
	c := &collector{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch []map[string]any
		_ = json.Unmarshal(body, &batch)
		c.mu.Lock()
		c.received = append(c.received, batch...)
		c.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *collector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.received)
}

// A full batch is shipped by the client's own flusher, so it arrives even
// when the request context the event came from is already cancelled (the
// old size-triggered flush ran on the request context and failed).
func TestClient_FullBatchShipsAfterRequestContextIsCancelled(t *testing.T) {
	col := newCollector(t)
	c := New(Config{BaseURL: col.srv.URL, MaxBatchSize: 2, FlushInterval: time.Hour})
	startLoop(t, c)
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Send(reqCtx, "s", map[string]any{"i": 1})
	c.Send(reqCtx, "s", map[string]any{"i": 2})

	deadline := time.Now().Add(2 * time.Second)
	for col.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := col.count(); got != 2 {
		t.Fatalf("delivered %d events, want 2", got)
	}
}

// While the ingest endpoint hangs, Send stays non-blocking and each stream
// buffers at most MaxBuffered events.
func TestClient_SendNeverBlocksAndBufferIsBounded(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	c := New(Config{BaseURL: srv.URL, MaxBatchSize: 5, MaxBuffered: 10, FlushInterval: time.Hour})
	startLoop(t, c)
	start := time.Now()
	for i := range 1000 {
		c.Send(context.Background(), "s", map[string]any{"i": i})
	}
	if el := time.Since(start); el > time.Second {
		t.Fatalf("1000 Sends took %s against a hung server", el)
	}
	// The flusher holds at most one in-flight batch (taken out of the
	// bucket), and the bucket at most MaxBuffered.
	c.mu.Lock()
	buffered := len(c.buckets["s"])
	c.mu.Unlock()
	if buffered > 10 {
		t.Fatalf("buffered %d events, want <= 10", buffered)
	}
	if c.Dropped() < 1000-10-10 {
		t.Fatalf("dropped %d events, want at least %d", c.Dropped(), 1000-20)
	}

	// Close honours its context: with the server still hung it returns
	// once the shutdown deadline passes.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { _ = c.Close(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after its context expired")
	}
}

// Sends racing Close are safe (run with -race), and Sends after Close are
// dropped rather than buffered forever.
func TestClient_SendRacingClose(t *testing.T) {
	col := newCollector(t)
	c := New(Config{BaseURL: col.srv.URL, MaxBatchSize: 3, FlushInterval: 5 * time.Millisecond})
	startLoop(t, c)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				c.Send(context.Background(), "s", map[string]any{"g": g, "i": i})
			}
		}()
	}
	time.Sleep(5 * time.Millisecond)
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	wg.Wait()
	before := col.count()
	c.Send(context.Background(), "s", map[string]any{"late": true})
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	c.mu.Lock()
	left := len(c.buckets["s"])
	c.mu.Unlock()
	if left != 0 || col.count() != before {
		t.Fatalf("a Send after Close was kept: buffered=%d delivered %d→%d", left, before, col.count())
	}
}

// flakyServer answers failCode while down is set, 200 otherwise, and records
// the "i" of every event it accepted, in arrival order.
type flakyServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	down bool
	code int
	got  []int
	hits int
}

func newFlakyServer(t *testing.T, code int) *flakyServer {
	t.Helper()
	f := &flakyServer{down: true, code: code}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits++
		if f.down {
			w.WriteHeader(f.code)
			return
		}
		var batch []map[string]any
		_ = json.Unmarshal(body, &batch)
		for _, e := range batch {
			f.got = append(f.got, int(e["i"].(float64)))
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *flakyServer) setDown(v bool) { f.mu.Lock(); f.down = v; f.mu.Unlock() }
func (f *flakyServer) received() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.got...)
}
func (f *flakyServer) attempts() int { f.mu.Lock(); defer f.mu.Unlock(); return f.hits }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A batch that fails during an outage is kept and shipped, in order and
// ahead of newer events, once OpenObserve is back.
func TestClient_FailedBatchIsRequeuedAndShippedAfterOutage(t *testing.T) {
	f := newFlakyServer(t, http.StatusServiceUnavailable)
	c := New(Config{BaseURL: f.srv.URL, MaxBatchSize: 3, FlushInterval: 10 * time.Millisecond})
	startLoop(t, c)
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	for i := range 3 {
		c.Send(context.Background(), "s", map[string]any{"i": i})
	}
	waitFor(t, "a failed attempt", func() bool { return f.attempts() >= 2 }) // retried on the tick
	c.Send(context.Background(), "s", map[string]any{"i": 3})

	f.setDown(false)
	waitFor(t, "recovery delivery", func() bool { return len(f.received()) == 4 })
	got := f.received()
	for i, v := range got {
		if v != i {
			t.Fatalf("delivery order = %v, want 0..3 with the requeued batch first", got)
		}
	}
	if d := c.Dropped(); d != 0 {
		t.Fatalf("dropped = %d, want 0", d)
	}
}

func TestClient_RequeueIsBoundedAndCountsDrops(t *testing.T) {
	c := New(Config{BaseURL: "http://127.0.0.1:1", MaxBatchSize: 2, MaxBuffered: 5, FlushInterval: time.Hour})
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	ev := func(i int) map[string]any { return map[string]any{"i": i} }
	// Two newer events are already buffered; a failed batch of 4 comes back.
	c.mu.Lock()
	c.buckets["s"] = []map[string]any{ev(4), ev(5)}
	c.mu.Unlock()
	c.requeue("s", []map[string]any{ev(0), ev(1), ev(2), ev(3)})

	c.mu.Lock()
	got := c.buckets["s"]
	c.mu.Unlock()
	if len(got) != 5 {
		t.Fatalf("buffered %d, want the bound of 5", len(got))
	}
	for i, e := range got {
		if e["i"] != i {
			t.Fatalf("buffer[%d] = %v, want the oldest events kept in order", i, e["i"])
		}
	}
	if d := c.Dropped(); d != 1 {
		t.Fatalf("dropped = %d, want 1 (the newest overflow)", d)
	}
}

// A batch the server rejects for good (4xx) must not poison the buffer by
// being retried forever; it is dropped and counted.
func TestClient_PermanentRejectionIsDroppedNotRetried(t *testing.T) {
	f := newFlakyServer(t, http.StatusBadRequest)
	c := New(Config{BaseURL: f.srv.URL, MaxBatchSize: 2, FlushInterval: 10 * time.Millisecond})
	startLoop(t, c)
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	c.Send(context.Background(), "s", map[string]any{"i": 0})
	c.Send(context.Background(), "s", map[string]any{"i": 1})
	waitFor(t, "drop count", func() bool { return c.Dropped() == 2 })
	n := f.attempts()
	time.Sleep(60 * time.Millisecond)
	if f.attempts() != n {
		t.Fatalf("a rejected batch was retried (%d -> %d attempts)", n, f.attempts())
	}
}

// 429 and 5xx are transient and retried.
func TestClient_TransientStatusesAreRetried(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
		f := newFlakyServer(t, code)
		c := New(Config{BaseURL: f.srv.URL, MaxBatchSize: 1, FlushInterval: 10 * time.Millisecond})
		startLoop(t, c)
		c.Send(context.Background(), "s", map[string]any{"i": 7})
		waitFor(t, "retry", func() bool { return f.attempts() >= 3 })
		f.setDown(false)
		waitFor(t, "delivery", func() bool { return len(f.received()) == 1 })
		_ = c.Close(context.Background())
	}
}

func TestClient_NewDoesNotStartFlusherUntilLoopRuns(t *testing.T) {
	col := newCollector(t)
	c := New(Config{BaseURL: col.srv.URL, MaxBatchSize: 100, FlushInterval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	c.Send(context.Background(), "s", map[string]any{"i": 1})
	time.Sleep(40 * time.Millisecond)
	if got := col.count(); got != 0 {
		t.Fatalf("delivered %d events before Loop started, want 0", got)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := col.count(); got != 1 {
		t.Fatalf("Close drained %d events, want 1", got)
	}
}

func TestClient_LoopFlushesAndStopsOnContextCancel(t *testing.T) {
	col := newCollector(t)
	c := New(Config{BaseURL: col.srv.URL, MaxBatchSize: 100, FlushInterval: 15 * time.Millisecond})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- background.Consumer(c.Loop())(ctx) }()

	c.Send(context.Background(), "s", map[string]any{"i": 1})
	waitFor(t, "periodic flush by loop", func() bool { return col.count() == 1 })

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("loop returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("loop did not stop after context cancellation")
	}

	// After the loop stops, events stay buffered until Close drains them.
	c.Send(context.Background(), "s", map[string]any{"i": 2})
	time.Sleep(40 * time.Millisecond)
	if got := col.count(); got != 1 {
		t.Fatalf("delivered %d events after loop stop, want 1", got)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := col.count(); got != 2 {
		t.Fatalf("Close drained total %d events, want 2", got)
	}
}

func TestClient_CloseStopsRunningLoopAndDrains(t *testing.T) {
	col := newCollector(t)
	c := New(Config{BaseURL: col.srv.URL, MaxBatchSize: 100, FlushInterval: time.Hour})
	startLoop(t, c)

	c.Send(context.Background(), "s", map[string]any{"i": 1})
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	c.mu.Lock()
	running := c.loopRunning
	c.mu.Unlock()
	if running {
		t.Fatal("loop still marked running after Close")
	}
	if got := col.count(); got != 1 {
		t.Fatalf("Close drained %d events, want 1", got)
	}
}
