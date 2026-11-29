package httpx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The client's own retries go through the host limiter the caller put on
// the context, so a 429/5xx retry burst is paced like any other request.
func TestGet_RetriesWaitOnTheHostLimiter(t *testing.T) {
	var mu sync.Mutex
	var stamps []time.Time
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		stamps = append(stamps, time.Now())
		mu.Unlock()
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	const interval = 400 * time.Millisecond // above the 200ms/400ms backoff
	lim := NewHostLimiter(interval)
	ctx := WithHostLimit(context.Background(), lim, 0)
	require.NoError(t, lim.Wait(ctx, srv.URL, 0)) // the caller's own wait for attempt 1
	_, status, err := NewClient(5*time.Second, "test").Get(ctx, srv.URL, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, stamps, 3)
	for i := 1; i < len(stamps); i++ {
		assert.GreaterOrEqual(t, stamps[i].Sub(stamps[i-1]), interval-20*time.Millisecond, "retry %d", i)
	}
}

// Hosts idle for longer than the idle TTL are pruned, so the map does not
// grow with every host ever crawled.
func TestHostLimiter_PrunesIdleHosts(t *testing.T) {
	lim := NewHostLimiter(time.Millisecond)
	now := time.Now()
	lim.now = func() time.Time { return now }
	for i := 0; i < 10; i++ {
		require.NoError(t, lim.Wait(context.Background(), fmt.Sprintf("https://h%d.example/x", i), 0))
	}
	require.Equal(t, 10, lim.size())

	now = now.Add(limiterIdleTTL + time.Minute)
	lim.lastSweep = time.Time{} // force the next Wait to sweep
	require.NoError(t, lim.Wait(context.Background(), "https://fresh.example/x", 0))
	assert.Equal(t, 1, lim.size(), "only the host just used remains")
}

func TestHostLimiter_SlowerRequestWins(t *testing.T) {
	lim := NewHostLimiter(10 * time.Millisecond)
	ctx := context.Background()
	require.NoError(t, lim.Wait(ctx, "https://a.example/1", 0))
	require.NoError(t, lim.Wait(ctx, "https://a.example/2", 80*time.Millisecond))
	start := time.Now()
	require.NoError(t, lim.Wait(ctx, "https://a.example/3", 0))
	assert.GreaterOrEqual(t, time.Since(start), 60*time.Millisecond, "the host stays at the slower rate")
}
