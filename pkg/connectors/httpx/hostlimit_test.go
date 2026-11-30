package httpx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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

// Slots are scheduled an interval apart, whatever the goroutines' wake-up
// jitter: OnGrant reports the scheduled time.
func TestHostLimiter_GrantedSlotsAreSpaced(t *testing.T) {
	const interval = 20 * time.Millisecond
	lim := NewHostLimiter(interval)
	var mu sync.Mutex
	var slots []time.Time
	lim.OnGrant(func(host string, at time.Time) {
		assert.Equal(t, "example.test", host)
		mu.Lock()
		slots = append(slots, at)
		mu.Unlock()
	})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, lim.Wait(context.Background(), "https://EXAMPLE.test/x", 0))
		}()
	}
	wg.Wait()
	require.Len(t, slots, 5)
	slices.SortFunc(slots, func(a, b time.Time) int { return a.Compare(b) })
	for i := 1; i < len(slots); i++ {
		// rate.Every stores the interval as a float rate: allow 1µs of rounding.
		assert.GreaterOrEqual(t, slots[i].Sub(slots[i-1]), interval-time.Microsecond)
	}
}

// A wait cut short by its context fails, gives its slot back and reports no
// grant.
func TestHostLimiter_CancelledWaitGivesTheSlotBack(t *testing.T) {
	lim := NewHostLimiter(time.Hour)
	grants := 0
	lim.OnGrant(func(string, time.Time) { grants++ })
	require.NoError(t, lim.Wait(context.Background(), "https://a.test/", 0))

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	err := lim.Wait(ctx, "https://a.test/", 0)
	require.ErrorIs(t, err, context.Canceled)

	short, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	require.ErrorIs(t, lim.Wait(short, "https://a.test/", 0), context.DeadlineExceeded,
		"a slot an hour away is refused at once under a 1s deadline")
	assert.Equal(t, 1, grants)
}

// With a shared key, retries are paced under the key's host: a request to
// one tenant host waits behind a grant another host of the same backend took.
func TestGet_SharedHostLimitPacesUnderTheKey(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	const interval = 500 * time.Millisecond
	lim := NewHostLimiter(0)
	var granted []string
	var mu sync.Mutex
	lim.OnGrant(func(host string, _ time.Time) {
		mu.Lock()
		granted = append(granted, host)
		mu.Unlock()
	})
	const key = "https://pod.example"
	ctx := WithSharedHostLimit(context.Background(), lim, interval, key)
	require.NoError(t, lim.Wait(ctx, key, interval))
	start := time.Now()
	_, status, err := NewClient(5*time.Second, "test").Get(ctx, srv.URL, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	assert.GreaterOrEqual(t, time.Since(start), interval-20*time.Millisecond, "the retry waited for the key's next slot")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"pod.example", "pod.example"}, granted, "every grant is under the shared key")
}
