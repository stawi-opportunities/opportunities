package extraction

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowChat is a chat endpoint that holds each request until release is
// closed and records the peak number of requests in flight at once.
type slowChat struct {
	srv      *httptest.Server
	release  chan struct{}
	inFlight atomic.Int32
	peak     atomic.Int32
	calls    atomic.Int32
}

func newSlowChat(t *testing.T) *slowChat {
	t.Helper()
	c := &slowChat{release: make(chan struct{})}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.calls.Add(1)
		n := c.inFlight.Add(1)
		for {
			p := c.peak.Load()
			if n <= p || c.peak.CompareAndSwap(p, n) {
				break
			}
		}
		select {
		case <-c.release:
		case <-r.Context().Done():
		}
		c.inFlight.Add(-1)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func TestChat_MaxConcurrencyBoundsInFlightCalls(t *testing.T) {
	tests := []struct {
		name     string
		limit    int
		callers  int
		wantPeak int32
	}{
		{name: "limit 1", limit: 1, callers: 6, wantPeak: 1},
		{name: "limit 2", limit: 2, callers: 10, wantPeak: 2},
		{name: "limit above callers", limit: 8, callers: 3, wantPeak: 3},
		{name: "0 means unlimited", limit: 0, callers: 5, wantPeak: 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newSlowChat(t)
			e := New(Config{BaseURL: c.srv.URL, Model: "m", ChatMaxConcurrency: tc.limit})

			var wg sync.WaitGroup
			errs := make(chan error, tc.callers)
			for range tc.callers {
				wg.Go(func() {
					_, err := e.chat(context.Background(), "p", true)
					errs <- err
				})
			}
			// Let every caller reach the server or the semaphore.
			deadline := time.Now().Add(2 * time.Second)
			for c.inFlight.Load() < tc.wantPeak && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			time.Sleep(100 * time.Millisecond)
			if got := c.inFlight.Load(); got != tc.wantPeak {
				t.Fatalf("in flight = %d, want %d", got, tc.wantPeak)
			}
			close(c.release)
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatalf("chat: %v", err)
				}
			}
			if got := c.peak.Load(); got != tc.wantPeak {
				t.Fatalf("peak in flight = %d, want %d", got, tc.wantPeak)
			}
			if got := c.calls.Load(); int(got) != tc.callers {
				t.Fatalf("calls = %d, want %d", got, tc.callers)
			}
		})
	}
}

func TestChat_WaitingForSlotRespectsContext(t *testing.T) {
	c := newSlowChat(t)
	defer close(c.release)
	e := New(Config{BaseURL: c.srv.URL, Model: "m", ChatMaxConcurrency: 1})

	// Occupy the only slot.
	go func() { _, _ = e.chat(context.Background(), "p", true) }()
	deadline := time.Now().Add(2 * time.Second)
	for c.inFlight.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c.inFlight.Load() != 1 {
		t.Fatal("first call never reached the server")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.chat(ctx, "p", true)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("waiter did not return promptly on ctx deadline")
	}
	if got := c.calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1 (the waiter must not reach the model)", got)
	}
}
