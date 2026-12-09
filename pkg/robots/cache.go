package robots

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

// ErrRateLimited is returned while a host answers its robots.txt with 429:
// the host is asking the crawler to slow down, so nothing is fetched from it
// for a short while (it wraps crawlpolicy.ErrRateLimited).
var ErrRateLimited = fmt.Errorf("robots.txt: %w", crawlpolicy.ErrRateLimited)

// DefaultMaxHosts bounds how many hosts' rules are cached.
const DefaultMaxHosts = 10000

// Fetcher GETs a robots.txt URL. It must not itself consult the cache.
type Fetcher func(ctx context.Context, robotsURL string) (body []byte, status int, err error)

const (
	// DefaultTTL is how long a fetched robots.txt is trusted (RFC 9309
	// section 2.4 recommends not caching for more than 24 hours).
	DefaultTTL = 24 * time.Hour
	// DefaultUnreachableTTL is how long an unreachable robots.txt (5xx,
	// network error) is remembered as "no hints" before it is read again.
	DefaultUnreachableTTL = 10 * time.Minute
	// rateLimitedTTL is how long a robots.txt answering 429 keeps the host
	// backed off before it is asked again (plus up to half again as jitter, so
	// hosts behind one rate limit are not all retried at once).
	rateLimitedTTL = 2 * time.Minute
)

// Cache answers CrawlDelay for any URL from the robots.txt of its host,
// fetched once per host and kept for the TTL. Concurrent callers for one
// host share a single fetch. It is safe for concurrent use.
type Cache struct {
	fetch          Fetcher
	userAgent      string
	ttl            time.Duration
	unreachableTTL time.Duration
	maxHosts       int
	now            func() time.Time

	mu    sync.Mutex
	hosts map[string]*entry
}

type entry struct {
	ready   chan struct{}
	rules   Rules
	expires time.Time
}

// Option configures a Cache.
type Option func(*Cache)

// WithTTL sets how long a fetched robots.txt is trusted.
func WithTTL(d time.Duration) Option { return func(c *Cache) { c.ttl = d } }

// WithUnreachableTTL sets how long an unreachable robots.txt is remembered.
func WithUnreachableTTL(d time.Duration) Option { return func(c *Cache) { c.unreachableTTL = d } }

// WithMaxHosts bounds the number of cached hosts (expired entries are
// evicted first, then the ones expiring soonest).
func WithMaxHosts(n int) Option { return func(c *Cache) { c.maxHosts = n } }

// WithClock overrides the clock (tests).
func WithClock(now func() time.Time) Option { return func(c *Cache) { c.now = now } }

// NewCache returns a cache that fetches robots.txt with fetch and applies
// the rules for userAgent.
func NewCache(fetch Fetcher, userAgent string, opts ...Option) *Cache {
	c := &Cache{
		fetch: fetch, userAgent: userAgent,
		ttl: DefaultTTL, unreachableTTL: DefaultUnreachableTTL, maxHosts: DefaultMaxHosts,
		now: time.Now, hosts: map[string]*entry{},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// CrawlDelay is the Crawl-delay rawURL's host asks of the crawler (zero
// when none, or when its robots.txt cannot be read), from the cached
// robots.txt (fetched if not cached yet). robots.txt itself is not paced by
// it. The error is ErrRateLimited while the host answers its robots.txt
// with 429, the caller's context error, or an unparsable URL; robots.txt
// rules never refuse a URL.
func (c *Cache) CrawlDelay(ctx context.Context, rawURL string) (time.Duration, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return 0, fmt.Errorf("robots: invalid url %q", rawURL)
	}
	if u.Path == "/robots.txt" {
		return 0, nil
	}
	rules, err := c.rulesFor(ctx, strings.ToLower(u.Scheme), strings.ToLower(u.Host))
	if err != nil {
		return 0, err
	}
	if rules.rateLimited {
		return 0, fmt.Errorf("%s: %w", u.Host, ErrRateLimited)
	}
	return rules.CrawlDelay(), nil
}

func (c *Cache) rulesFor(ctx context.Context, scheme, host string) (Rules, error) {
	key := scheme + "://" + host
	for {
		c.mu.Lock()
		e, ok := c.hosts[key]
		if ok {
			select {
			case <-e.ready:
				if c.now().Before(e.expires) {
					c.mu.Unlock()
					return e.rules, nil
				}
				// Expired: fall through and refetch.
			default:
				c.mu.Unlock()
				select {
				case <-e.ready:
					continue
				case <-ctx.Done():
					return Rules{}, fmt.Errorf("robots: wait for %s: %w", key, ctx.Err())
				}
			}
		}
		e = &entry{ready: make(chan struct{})}
		c.evictLocked()
		c.hosts[key] = e
		c.mu.Unlock()

		rules, ttl, ferr := c.load(ctx, key+"/robots.txt")
		c.mu.Lock()
		if ferr != nil {
			// The caller's context ended: nothing was learnt about the
			// host, so do not cache a verdict.
			delete(c.hosts, key)
			close(e.ready)
			c.mu.Unlock()
			return Rules{}, ferr
		}
		e.rules, e.expires = rules, c.now().Add(ttl)
		close(e.ready)
		c.mu.Unlock()
		return rules, nil
	}
}

// evictLocked keeps the cache under maxHosts before an insert: expired
// entries go first, then the ones expiring soonest. Entries still being
// fetched are kept. Caller holds c.mu.
func (c *Cache) evictLocked() {
	if c.maxHosts <= 0 || len(c.hosts) < c.maxHosts {
		return
	}
	now := c.now()
	for k, e := range c.hosts {
		if isReady(e) && !now.Before(e.expires) {
			delete(c.hosts, k)
		}
	}
	for len(c.hosts) >= c.maxHosts {
		oldest, found := "", false
		var at time.Time
		for k, e := range c.hosts {
			if isReady(e) && (!found || e.expires.Before(at)) {
				oldest, at, found = k, e.expires, true
			}
		}
		if !found {
			return
		}
		delete(c.hosts, oldest)
	}
}

func isReady(e *entry) bool {
	select {
	case <-e.ready:
		return true
	default:
		return false
	}
}

// load fetches and parses one robots.txt. 2xx is parsed; anything else
// (4xx, 5xx, a network error, an unresolved 1xx/3xx) means no hints, the
// failures remembered only briefly. A 429 (after the fetcher's own
// back-off) backs the host off for a short, jittered while.
func (c *Cache) load(ctx context.Context, robotsURL string) (Rules, time.Duration, error) {
	body, status, err := c.fetch(ctx, robotsURL)
	if ctx.Err() != nil {
		return Rules{}, 0, fmt.Errorf("robots: fetch %s: %w", robotsURL, ctx.Err())
	}
	switch {
	case err == nil && status == http.StatusTooManyRequests:
		return Rules{rateLimited: true}, rateLimitedTTL + time.Duration(rand.Int64N(int64(rateLimitedTTL/2))), nil //nolint:gosec // jitter
	case err == nil && status >= 200 && status < 300:
		return Parse(string(body), c.userAgent), c.ttl, nil
	case err == nil && status >= 400 && status < 500:
		return AllowAll(), c.ttl, nil
	default:
		return AllowAll(), c.unreachableTTL, nil
	}
}
