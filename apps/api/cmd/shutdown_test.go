package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/analytics"
)

// Frame passes cleanup methods a context without a deadline; closeWithin must
// still return promptly when the ingest endpoint hangs.
func TestCloseWithin_BoundsAHungAnalyticsFlush(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	c := analytics.New(analytics.Config{BaseURL: srv.URL, MaxBatchSize: 100, FlushInterval: time.Hour})
	c.Send(context.Background(), "s", map[string]any{"i": 1})

	done := make(chan struct{})
	start := time.Now()
	go func() {
		closeWithin(context.Background(), c, 200*time.Millisecond) // no deadline on the parent
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("closeWithin hung on a context without a deadline")
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("closeWithin took %s, want about the 200ms bound", el)
	}
}

func TestCloseWithin_NilClientIsSafe(t *testing.T) {
	var c *analytics.Client
	closeWithin(context.Background(), c, time.Second)
}
