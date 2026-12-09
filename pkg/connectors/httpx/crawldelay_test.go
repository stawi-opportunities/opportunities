package httpx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A host's robots.txt Crawl-delay spaces the crawler's requests to it: after
// the first request, the shared limiter keeps them at least that far apart,
// although its own interval is shorter.
func TestCrawlDelayIsHonoured(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = fmt.Fprint(w, "User-agent: *\nCrawl-delay: 0.3\nAllow: /\n")
			return
		}
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer srv.Close()

	lim := NewHostLimiter(10 * time.Millisecond)
	var mu sync.Mutex
	var grants []time.Time
	lim.OnGrant(func(_ string, at time.Time) {
		mu.Lock()
		grants = append(grants, at)
		mu.Unlock()
	})
	c := NewClient(5*time.Second, botUA).HonourCrawlDelay()
	ctx := context.Background()
	for i := range 3 {
		u := fmt.Sprintf("%s/job/%d", srv.URL, i)
		require.NoError(t, lim.Wait(ctx, u, 0))
		_, _, err := c.Get(WithHostLimit(ctx, lim, 0), u, nil)
		require.NoError(t, err)
	}
	mu.Lock()
	defer mu.Unlock()
	// grants: job/0, robots.txt (paced fetch), job/1, job/2.
	require.GreaterOrEqual(t, len(grants), 3)
	last := grants[len(grants)-1]
	prev := grants[len(grants)-2]
	require.GreaterOrEqual(t, last.Sub(prev), 290*time.Millisecond, "requests after the robots.txt read are a Crawl-delay apart")
}

// SlowDown never speeds a host up, and ignores a delay at or below the
// limiter's own interval.
func TestSlowDownOnlySlows(t *testing.T) {
	lim := NewHostLimiter(time.Second)
	lim.SlowDown("https://a.example/x", 500*time.Millisecond)
	require.Zero(t, lim.size(), "below the interval: nothing to do")
	lim.SlowDown("https://a.example/x", 3*time.Second)
	lim.SlowDown("https://a.example/y", 2*time.Second)
	lim.mu.Lock()
	defer lim.mu.Unlock()
	require.InDelta(t, 1.0/3, float64(lim.hosts["a.example"].lim.Limit()), 1e-9)
}
