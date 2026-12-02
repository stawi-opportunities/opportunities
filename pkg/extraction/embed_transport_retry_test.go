package extraction

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// resetFirst answers the first n connections by closing them without a
// response (a connection reset), then serves a valid embedding.
func resetFirst(n int32, hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) <= n {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2,0.3]}]}`))
	}
}

// The worker's embedding client has no Frame retry, so the extractor's own
// loop must absorb one connection reset (the POST is idempotent).
func TestEmbed_RetriesTransportErrors(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(resetFirst(1, &hits))
	defer srv.Close()

	e := New(Config{EmbeddingBaseURL: srv.URL, EmbeddingModel: "m", HTTPClient: &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
		Timeout:   10 * time.Second,
	}})
	vec, err := e.Embed(context.Background(), "hello")
	if err != nil {
		t.Fatalf("Embed after one reset: %v", err)
	}
	if len(vec) != 3 || hits.Load() != 2 {
		t.Fatalf("vec=%v hits=%d, want 3 floats after 2 requests", vec, hits.Load())
	}
}

func TestEmbed_TransportRetryStopsOnCancel(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(resetFirst(100, &hits))
	defer srv.Close()

	e := New(Config{EmbeddingBaseURL: srv.URL, EmbeddingModel: "m", HTTPClient: &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
	}})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for hits.Load() < 1 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	_, err := e.Embed(ctx, "hello")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("Embed kept waiting %s after cancel", time.Since(start))
	}
}

func TestEmbed_GivesUpAfterMaxAttempts(t *testing.T) {
	if testing.Short() {
		t.Skip("waits through the real backoff")
	}
	var hits atomic.Int32
	srv := httptest.NewServer(resetFirst(100, &hits))
	defer srv.Close()

	e := New(Config{EmbeddingBaseURL: srv.URL, EmbeddingModel: "m", HTTPClient: &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
	}})
	if _, err := e.Embed(context.Background(), "hello"); err == nil {
		t.Fatal("Embed succeeded against a server that always resets")
	}
	if hits.Load() != 4 {
		t.Fatalf("hits = %d, want 4 attempts", hits.Load())
	}
}
