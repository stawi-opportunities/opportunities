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

func TestCacheStatusPolicy(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		err         error
		want        bool
		unreachable bool
		rateLimited bool
	}{
		{"2xx is parsed", 200, nil, false, false, false},
		{"404 means no rules", 404, nil, true, false, false},
		{"401 means no rules", 401, nil, true, false, false},
		{"429 is rate-limited, not unreachable", 429, nil, false, false, true},
		{"5xx is unreachable", 503, nil, false, true, false},
		{"network error is unreachable", 0, errors.New("dial tcp: refused"), false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			site := &fakeSite{body: "User-agent: *\nDisallow: /private\n", status: tc.status, err: tc.err}
			c := NewCache(site.fetch, ua)
			got, err := c.Allowed(context.Background(), "https://example.org/private/1")
			switch {
			case tc.unreachable:
				require.ErrorIs(t, err, ErrUnreachable, "an unreadable robots.txt is a failure, not a disallow")
				require.NotErrorIs(t, err, crawlpolicy.ErrRateLimited)
			case tc.rateLimited:
				require.ErrorIs(t, err, crawlpolicy.ErrRateLimited, "a 429 is the host asking us to slow down")
				require.NotErrorIs(t, err, ErrUnreachable, "and not a failure")
			default:
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCacheFetchesOncePerHostUntilExpiry(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	site := &fakeSite{body: "User-agent: *\nDisallow: /a\n", status: 200}
	c := NewCache(site.fetch, ua, WithTTL(time.Hour), WithClock(func() time.Time { return now }))
	ctx := context.Background()

	for _, u := range []string{"https://example.org/a", "https://example.org/b", "https://EXAMPLE.org/c"} {
		_, err := c.Allowed(ctx, u)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, site.calls.Load(), "one fetch per host")

	_, err := c.Allowed(ctx, "https://other.example.org/a")
	require.NoError(t, err)
	assert.EqualValues(t, 2, site.calls.Load(), "hosts are cached separately")

	now = now.Add(2 * time.Hour)
	site.mu.Lock()
	site.body = "User-agent: *\nDisallow: /b\n"
	site.mu.Unlock()
	ok, err := c.Allowed(ctx, "https://example.org/a")
	require.NoError(t, err)
	assert.True(t, ok, "expired rules are refetched")
	assert.EqualValues(t, 3, site.calls.Load())
}

func TestCacheUnreachableIsRetriedSooner(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	site := &fakeSite{status: 503}
	c := NewCache(site.fetch, ua, WithUnreachableTTL(10*time.Minute), WithClock(func() time.Time { return now }))
	ctx := context.Background()
	ok, err := c.Allowed(ctx, "https://example.org/jobs")
	require.ErrorIs(t, err, ErrUnreachable)
	assert.False(t, ok)

	site.mu.Lock()
	site.status, site.body = 200, "User-agent: *\nAllow: /\n"
	site.mu.Unlock()
	now = now.Add(11 * time.Minute)
	ok, err = c.Allowed(ctx, "https://example.org/jobs")
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestCacheSharesOneFetchAcrossConcurrentCallers(t *testing.T) {
	site := &fakeSite{body: "User-agent: *\nDisallow:\n", status: 200, gate: make(chan struct{})}
	c := NewCache(site.fetch, ua)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := c.Allowed(context.Background(), "https://example.org/x")
			assert.NoError(t, err)
			assert.True(t, ok)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(site.gate)
	wg.Wait()
	assert.EqualValues(t, 1, site.calls.Load())
}

func TestCacheDoesNotCacheACancelledFetch(t *testing.T) {
	site := &fakeSite{body: "User-agent: *\nAllow: /\n", status: 200, gate: make(chan struct{})}
	c := NewCache(site.fetch, ua)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Allowed(ctx, "https://example.org/x")
	require.ErrorIs(t, err, context.Canceled)

	close(site.gate)
	ok, err := c.Allowed(context.Background(), "https://example.org/x")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.EqualValues(t, 2, site.calls.Load())
}

func TestCacheAlwaysAllowsRobotsTxt(t *testing.T) {
	site := &fakeSite{status: 503}
	c := NewCache(site.fetch, ua)
	ok, err := c.Allowed(context.Background(), "https://example.org/robots.txt")
	require.NoError(t, err)
	assert.True(t, ok)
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
		_, err := c.Allowed(ctx, "https://h"+string(rune('a'+i))+".example.org/")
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
