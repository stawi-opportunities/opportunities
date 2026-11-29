package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A 429 with Retry-After is retried no sooner than the server asked.
func TestGet_HonoursRetryAfterSeconds(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	start := time.Now()
	body, status, err := NewClient(5*time.Second, "test").Get(context.Background(), srv.URL, nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "ok", string(body))
	assert.EqualValues(t, 2, calls.Load())
	assert.GreaterOrEqual(t, time.Since(start), time.Second, "waited the Retry-After, not the 200ms backoff")
}

// A Retry-After longer than the client is willing to wait ends the retries
// at once with the 429, so the crawl yields the slice for later instead of
// hammering the host.
func TestGet_LongRetryAfterStopsRetrying(t *testing.T) {
	for _, header := range []string{"120", time.Now().Add(10 * time.Minute).UTC().Format(http.TimeFormat)} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", header)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		start := time.Now()
		_, status, err := NewClient(5*time.Second, "test").Get(context.Background(), srv.URL, nil)
		srv.Close()
		require.Error(t, err)
		assert.Equal(t, http.StatusTooManyRequests, status)
		assert.EqualValues(t, 1, calls.Load(), header)
		assert.Less(t, time.Since(start), 2*time.Second)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Duration{
		"":    0,
		"7":   7 * time.Second,
		"-3":  0,
		"bad": 0,
		// Huge delay-seconds must not overflow the Duration multiply.
		"9223372037":  maxRetryAfterHeader,
		"99999999999": maxRetryAfterHeader,
		now.Add(90 * time.Second).Format(http.TimeFormat): 90 * time.Second,
		now.Add(-time.Minute).Format(http.TimeFormat):     0,
	}
	for in, want := range cases {
		assert.Equal(t, want, parseRetryAfter(in, now), in)
	}
}
