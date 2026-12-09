package robots

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

const ua = "opportunities-bot/2.0 (+https://stawicv.com)"

type fakeSite struct {
	mu     sync.Mutex
	body   string
	status int
	err    error
	calls  atomic.Int32
	gate   chan struct{} // when set, each fetch waits on it
}

func (f *fakeSite) fetch(ctx context.Context, _ string) ([]byte, int, error) {
	f.calls.Add(1)
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return []byte(f.body), f.status, f.err
}

// robots.txt never refuses a URL: a disallowing file, a missing one and an
// unreadable one all crawl; only a 429 holds the host back (rate limit),
// and a readable file's Crawl-delay is the hint.
func TestCacheStatusPolicy(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		err         error
		wantDelay   time.Duration
		rateLimited bool
	}{
		{"2xx is parsed for its Crawl-delay", 200, nil, 5 * time.Second, false},
		{"404 means no hints", 404, nil, 0, false},
		{"401 means no hints", 401, nil, 0, false},
		{"429 is rate-limited", 429, nil, 0, true},
		{"5xx means no hints", 503, nil, 0, false},
		{"network error means no hints", 0, errors.New("dial tcp: refused"), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			site := &fakeSite{body: "User-agent: *\nDisallow: /\nCrawl-delay: 5\n", status: tc.status, err: tc.err}
			c := NewCache(site.fetch, ua)
			got, err := c.CrawlDelay(context.Background(), "https://example.org/private/1")
			if tc.rateLimited {
				require.ErrorIs(t, err, crawlpolicy.ErrRateLimited, "a 429 is the host asking us to slow down")
			} else {
				require.NoError(t, err, "robots.txt never refuses a URL")
			}
			assert.Equal(t, tc.wantDelay, got)
		})
	}
}

func TestCacheFetchesOncePerHostUntilExpiry(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	site := &fakeSite{body: "User-agent: *\nCrawl-delay: 1\n", status: 200}
	c := NewCache(site.fetch, ua, WithTTL(time.Hour), WithClock(func() time.Time { return now }))
	ctx := context.Background()

	for _, u := range []string{"https://example.org/a", "https://example.org/b", "https://EXAMPLE.org/c"} {
		_, err := c.CrawlDelay(ctx, u)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, site.calls.Load(), "one fetch per host")

	_, err := c.CrawlDelay(ctx, "https://other.example.org/a")
	require.NoError(t, err)
	assert.EqualValues(t, 2, site.calls.Load(), "hosts are cached separately")

	now = now.Add(2 * time.Hour)
	site.mu.Lock()
	site.body = "User-agent: *\nCrawl-delay: 7\n"
	site.mu.Unlock()
	d, err := c.CrawlDelay(ctx, "https://example.org/a")
	require.NoError(t, err)
	assert.Equal(t, 7*time.Second, d, "expired rules are refetched")
	assert.EqualValues(t, 3, site.calls.Load())
}

func TestCacheUnreachableIsRetriedSooner(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	site := &fakeSite{status: 503}
	c := NewCache(site.fetch, ua, WithUnreachableTTL(10*time.Minute), WithClock(func() time.Time { return now }))
	ctx := context.Background()
	d, err := c.CrawlDelay(ctx, "https://example.org/jobs")
	require.NoError(t, err, "an unreadable robots.txt does not close the host")
	assert.Zero(t, d)

	site.mu.Lock()
	site.status, site.body = 200, "User-agent: *\nCrawl-delay: 3\n"
	site.mu.Unlock()
	now = now.Add(11 * time.Minute)
	d, err = c.CrawlDelay(ctx, "https://example.org/jobs")
	require.NoError(t, err)
	assert.Equal(t, 3*time.Second, d)
}

func TestCacheSharesOneFetchAcrossConcurrentCallers(t *testing.T) {
	site := &fakeSite{body: "User-agent: *\nCrawl-delay: 2\n", status: 200, gate: make(chan struct{})}
	c := NewCache(site.fetch, ua)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := c.CrawlDelay(context.Background(), "https://example.org/x")
			assert.NoError(t, err)
			assert.Equal(t, 2*time.Second, d)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(site.gate)
	wg.Wait()
	assert.EqualValues(t, 1, site.calls.Load())
}

func TestCacheDoesNotCacheACancelledFetch(t *testing.T) {
	site := &fakeSite{body: "User-agent: *\nCrawl-delay: 2\n", status: 200, gate: make(chan struct{})}
	c := NewCache(site.fetch, ua)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.CrawlDelay(ctx, "https://example.org/x")
	require.ErrorIs(t, err, context.Canceled)

	close(site.gate)
	d, err := c.CrawlDelay(context.Background(), "https://example.org/x")
	require.NoError(t, err)
	assert.Equal(t, 2*time.Second, d)
	assert.EqualValues(t, 2, site.calls.Load())
}

func TestCacheDoesNotPaceRobotsTxt(t *testing.T) {
	site := &fakeSite{status: 429}
	c := NewCache(site.fetch, ua)
	d, err := c.CrawlDelay(context.Background(), "https://example.org/robots.txt")
	require.NoError(t, err)
	assert.Zero(t, d)
	assert.EqualValues(t, 0, site.calls.Load())
}

// The cache stays bounded: past maxHosts, expired hosts go first, then the
// ones expiring soonest.
func TestCacheEvictsBeyondMaxHosts(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	site := &fakeSite{body: "User-agent: *\nAllow: /\n", status: 200}
	c := NewCache(site.fetch, ua, WithMaxHosts(3), WithClock(func() time.Time { return now }))
	ctx := context.Background()
	for i := range 5 {
		now = now.Add(time.Minute)
		_, err := c.CrawlDelay(ctx, "https://h"+string(rune('a'+i))+".example.org/")
		require.NoError(t, err)
	}
	c.mu.Lock()
	n := len(c.hosts)
	_, newest := c.hosts["https://he.example.org"]
	_, oldest := c.hosts["https://ha.example.org"]
	c.mu.Unlock()
	assert.LessOrEqual(t, n, 3)
	assert.True(t, newest)
	assert.False(t, oldest)
}
