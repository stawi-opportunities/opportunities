package robots

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

// ErrDisallowed is returned for a URL the site's robots.txt forbids.
var ErrDisallowed = errors.New("robots.txt disallows this URL")

// ErrUnreachable is returned while a host's robots.txt cannot be read
// (5xx, network error): nothing is fetched from the host, and unlike
// ErrDisallowed it is a failure to retry, not the site's decision.
var ErrUnreachable = errors.New("robots.txt unreachable")

// ErrRateLimited is returned while a host answers its robots.txt with 429:
// nothing is fetched from the host, but it is the site asking the crawler
// to slow down, not a failure (it wraps crawlpolicy.ErrRateLimited).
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
	// network error) keeps a host disallowed before it is fetched again.
	DefaultUnreachableTTL = 10 * time.Minute
	// rateLimitedTTL is how long a robots.txt answering 429 keeps the host
	// closed before it is asked again (plus up to half again as jitter, so
	// hosts behind one rate limit are not all retried at once).
	rateLimitedTTL = 2 * time.Minute
)

// Cache answers Allowed for any URL from the robots.txt of its host,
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

// WithUnreachableTTL sets how long an unreachable robots.txt blocks a host.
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

// IsRobotsURL reports whether rawURL is a site's /robots.txt.
func IsRobotsURL(u *url.URL) bool { return u.Path == "/robots.txt" }

// Allowed reports whether the crawler may fetch rawURL. It returns an
// error when the URL cannot be parsed, when ctx ends while the host's
// robots.txt is being read, and (ErrUnreachable) while the host's
// robots.txt cannot be read; robots.txt itself is always allowed.
func (c *Cache) Allowed(ctx context.Context, rawURL string) (bool, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false, fmt.Errorf("robots: invalid url %q", rawURL)
	}
	if IsRobotsURL(u) {
		return true, nil
	}
	rules, err := c.rulesFor(ctx, strings.ToLower(u.Scheme), strings.ToLower(u.Host))
	if err != nil {
		return false, err
	}
	if rules.RateLimited() {
		return false, fmt.Errorf("%s: %w", u.Host, ErrRateLimited)
	}
	if rules.Unreachable() {
		return false, fmt.Errorf("%s: %w", u.Host, ErrUnreachable)
	}
	return rules.Allowed(PathOf(u)), nil
}

// CrawlDelay is the Crawl-delay rawURL's host asks of the crawler (zero
// when none, or while its robots.txt cannot be read), from the cached
// robots.txt (fetched if not cached yet).
func (c *Cache) CrawlDelay(ctx context.Context, rawURL string) time.Duration {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return 0
	}
	rules, err := c.rulesFor(ctx, strings.ToLower(u.Scheme), strings.ToLower(u.Host))
	if err != nil {
		return 0
	}
	return rules.CrawlDelay()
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

// load fetches and parses one robots.txt. 2xx is parsed; any other 4xx
// means no restrictions (RFC 9309 section 2.3.1.3); 5xx and network errors
// mean the site is unreachable and everything is disallowed for a short
// while (section 2.3.1.4). A 429 (after the fetcher's own back-off) closes
// the host for a short, jittered while as rate-limited, not unreachable.
func (c *Cache) load(ctx context.Context, robotsURL string) (Rules, time.Duration, error) {
	body, status, err := c.fetch(ctx, robotsURL)
	if ctx.Err() != nil {
		return Rules{}, 0, fmt.Errorf("robots: fetch %s: %w", robotsURL, ctx.Err())
	}
	switch {
	case err == nil && status == http.StatusTooManyRequests:
		return rateLimitedRules(), rateLimitedTTL + time.Duration(rand.Int64N(int64(rateLimitedTTL/2))), nil //nolint:gosec // jitter
	case err != nil || status >= 500 || status == 0:
		return unreachableRules(), c.unreachableTTL, nil
	case status >= 200 && status < 300:
		return Parse(string(body), c.userAgent), c.ttl, nil
	case status >= 400:
		return AllowAll(), c.ttl, nil
	default:
		// 1xx/3xx left unresolved by the client: treat as unreachable.
		return unreachableRules(), c.unreachableTTL, nil
	}
}
