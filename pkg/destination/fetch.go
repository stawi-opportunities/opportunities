package destination

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// HTTPDoer is the client surface the fetcher uses. Production passes
// httpx.NewPublicNoRedirectClient: every hop is dialled through the
// public-address guard and bounded by the client's timeout.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// FetchConfig bounds the fetcher.
type FetchConfig struct {
	// UserAgent is the crawler's own identity (USER_AGENT). No browser
	// emulation: the destination sees who is asking.
	UserAgent string
	// MaxHops caps redirects (HTTP and meta refresh) per fetch.
	MaxHops int
	// MaxShorteners caps URL shorteners in one chain.
	MaxShorteners int
	// MaxBodyBytes caps an HTML response body; MaxAPIBodyBytes an ATS API
	// answer (some list a whole board in one response).
	MaxBodyBytes    int64
	MaxAPIBodyBytes int64
	// HostInterval is the minimum spacing between two requests to one host;
	// a robots.txt Crawl-delay can only lengthen it.
	HostInterval time.Duration
	// RobotsTTL is how long a host's robots.txt is cached.
	RobotsTTL time.Duration
}

func (c FetchConfig) withDefaults() FetchConfig {
	if c.MaxHops <= 0 {
		c.MaxHops = 5
	}
	if c.MaxShorteners <= 0 {
		c.MaxShorteners = 2
	}
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = 3 << 20
	}
	if c.MaxAPIBodyBytes <= 0 {
		c.MaxAPIBodyBytes = 32 << 20
	}
	if c.HostInterval <= 0 {
		c.HostInterval = 2 * time.Second
	}
	if c.RobotsTTL <= 0 {
		c.RobotsTTL = 6 * time.Hour
	}
	return c
}

// Page is one fetched document at the end of its redirect chain.
type Page struct {
	// URL is the final URL; Hops lists every URL requested, in order.
	URL    string
	Hops   []string
	Status int
	Header http.Header
	Body   []byte
}

// Stop kinds a fetch can end with before a usable page.
const (
	StopTrap        = "trap"
	StopRobots      = "robots"
	StopUnreachable = "unreachable"
)

// Trap reasons.
const (
	TrapRedirectLoop     = "redirect_loop"
	TrapTooManyRedirects = "too_many_redirects"
	TrapShortenerChain   = "shortener_chain"
	TrapParameterSpace   = "parameter_space"
	TrapBadURL           = "bad_url"
	TrapNonPublic        = "non_public_address"
	TrapChallenge        = "challenge"
	TrapCaptcha          = "captcha"
	TrapLogin            = "login"
	TrapJSRequired       = "js_required"
	TrapInterstitial     = "interstitial"
)

// StopError ends a fetch without a usable page.
type StopError struct {
	Kind   string // StopTrap, StopRobots or StopUnreachable
	Reason string
	URL    string
	Err    error
}

func (e *StopError) Error() string {
	msg := fmt.Sprintf("destination: %s (%s) at %s", e.Kind, e.Reason, e.URL)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *StopError) Unwrap() error { return e.Err }

// Fetcher fetches pages hop by hop under the crawler's politeness rules.
type Fetcher struct {
	doer    HTTPDoer
	cfg     FetchConfig
	limiter *httpx.HostLimiter
	robots  *robotsCache
}

// NewFetcher builds a Fetcher. limiter is the process-wide per-host limiter
// shared with the crawl (nil gets a private one at cfg.HostInterval).
func NewFetcher(doer HTTPDoer, limiter *httpx.HostLimiter, cfg FetchConfig) *Fetcher {
	if cfg.HostInterval <= 0 && limiter != nil {
		cfg.HostInterval = limiter.Interval()
	}
	cfg = cfg.withDefaults()
	if limiter == nil {
		limiter = httpx.NewHostLimiter(cfg.HostInterval)
	}
	return &Fetcher{doer: doer, cfg: cfg, limiter: limiter, robots: newRobotsCache(doer, cfg.UserAgent, cfg.RobotsTTL)}
}

var metaRefreshRe = regexp.MustCompile(`(?is)<meta[^>]+http-equiv\s*=\s*["']?refresh["']?[^>]*>`)
var metaRefreshContentRe = regexp.MustCompile(`(?is)content\s*=\s*["']\s*(\d+)\s*;\s*url\s*=\s*['"]?([^"'>]+)`)

// metaRefreshTarget returns the target of an immediate (<= 5 s) meta
// refresh, or "".
func metaRefreshTarget(body []byte) string {
	head := body
	if len(head) > 64<<10 {
		head = head[:64<<10]
	}
	tag := metaRefreshRe.Find(head)
	if tag == nil {
		return ""
	}
	m := metaRefreshContentRe.FindSubmatch(tag)
	if m == nil {
		return ""
	}
	if d, err := strconv.Atoi(string(m[1])); err != nil || d > 5 {
		return ""
	}
	return strings.TrimSpace(string(m[2]))
}

// Fetch GETs rawURL and follows its redirects (Location and immediate meta
// refresh) one hop at a time. Each hop is checked against robots.txt,
// waits its turn on the host limiter and is refused if it loops, exceeds
// the hop cap, chains too many shorteners, wanders into a parameter space
// or leaves http(s). A response that is not a redirect ends the fetch,
// whatever its status.
func (f *Fetcher) Fetch(ctx context.Context, rawURL, accept string) (*Page, error) {
	return f.fetch(ctx, rawURL, accept, f.cfg.MaxBodyBytes)
}

// FetchAPI is Fetch for an ATS API answer, with the larger body cap.
func (f *Fetcher) FetchAPI(ctx context.Context, rawURL, accept string) (*Page, error) {
	return f.fetch(ctx, rawURL, accept, f.cfg.MaxAPIBodyBytes)
}

func (f *Fetcher) fetch(ctx context.Context, rawURL, accept string, limit int64) (*Page, error) {
	visited := map[string]bool{}
	shorteners := 0
	cur := rawURL
	var hops []string
	for hop := 0; ; hop++ {
		u, err := url.Parse(strings.TrimSpace(cur))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return nil, &StopError{Kind: StopTrap, Reason: TrapBadURL, URL: cur, Err: err}
		}
		if hop > f.cfg.MaxHops {
			return nil, &StopError{Kind: StopTrap, Reason: TrapTooManyRedirects, URL: cur}
		}
		key := visitKey(u)
		if visited[key] {
			return nil, &StopError{Kind: StopTrap, Reason: TrapRedirectLoop, URL: cur}
		}
		visited[key] = true
		if isParameterSpace(u) {
			return nil, &StopError{Kind: StopTrap, Reason: TrapParameterSpace, URL: cur}
		}
		if isShortener(u.Hostname()) {
			shorteners++
			if shorteners > f.cfg.MaxShorteners {
				return nil, &StopError{Kind: StopTrap, Reason: TrapShortenerChain, URL: cur}
			}
		}
		hops = append(hops, u.String())

		allowed, delay, rerr := f.robots.allowed(ctx, u, f.limiter, f.cfg.HostInterval)
		if rerr != nil {
			return nil, rerr
		}
		if !allowed {
			return nil, &StopError{Kind: StopRobots, Reason: "disallowed", URL: u.String()}
		}
		if err := f.limiter.Wait(ctx, u.String(), max(f.cfg.HostInterval, delay)); err != nil {
			return nil, err
		}
		resp, body, err := f.get(ctx, u.String(), accept, limit)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, httpx.ErrNonPublicAddress) {
				return nil, &StopError{Kind: StopTrap, Reason: TrapNonPublic, URL: u.String(), Err: err}
			}
			return nil, &StopError{Kind: StopUnreachable, Reason: "network", URL: u.String(), Err: err}
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			if loc == "" {
				return &Page{URL: u.String(), Hops: hops, Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
			}
			next, perr := u.Parse(loc)
			if perr != nil {
				return nil, &StopError{Kind: StopTrap, Reason: TrapBadURL, URL: loc, Err: perr}
			}
			cur = next.String()
			continue
		}
		if resp.StatusCode == http.StatusOK {
			if target := metaRefreshTarget(body); target != "" {
				if next, perr := u.Parse(target); perr == nil && visitKey(next) != key {
					cur = next.String()
					continue
				}
			}
		}
		return &Page{URL: u.String(), Hops: hops, Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
	}
}

func (f *Fetcher) get(ctx context.Context, target, accept string, limit int64) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", f.cfg.UserAgent)
	if accept == "" {
		accept = "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en;q=0.9,*;q=0.5")
	resp, err := f.doer.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, nil, fmt.Errorf("read body: %w", err)
	}
	return resp, body, nil
}

// robotsCache caches each host's robots.txt rules. Concurrent lookups of
// one host share a single fetch.
type robotsCache struct {
	doer HTTPDoer
	ua   string
	ttl  time.Duration
	now  func() time.Time

	mu      sync.Mutex
	entries map[string]robotsEntry
	group   singleflight.Group
}

type robotsEntry struct {
	rules sourceverify.RobotRules
	all   bool // allow everything (no usable robots.txt)
	none  bool // disallow everything (robots.txt unreachable)
	// nonPublic: the host resolves to a non-public address.
	nonPublic bool
	expires   time.Time
}

// maxRobotsEntries bounds the cache; expired entries are swept past it.
const maxRobotsEntries = 20000

// unreachableRobotsTTL: a robots.txt that could not be read (5xx, network)
// means "crawl nothing" (RFC 9309 2.3.1.4) for this long.
const unreachableRobotsTTL = 30 * time.Minute

func newRobotsCache(doer HTTPDoer, ua string, ttl time.Duration) *robotsCache {
	return &robotsCache{doer: doer, ua: ua, ttl: ttl, now: time.Now, entries: map[string]robotsEntry{}}
}

// allowed reports whether u may be fetched, and the host's Crawl-delay.
func (c *robotsCache) allowed(ctx context.Context, u *url.URL, limiter *httpx.HostLimiter, interval time.Duration) (bool, time.Duration, error) {
	origin := strings.ToLower(u.Scheme + "://" + u.Host)
	c.mu.Lock()
	e, ok := c.entries[origin]
	c.mu.Unlock()
	if !ok || c.now().After(e.expires) {
		v, err, _ := c.group.Do(origin, func() (any, error) {
			entry := c.load(ctx, origin, limiter, interval)
			if ctx.Err() != nil {
				// A cancelled lookup says nothing about the host: not cached.
				return nil, ctx.Err()
			}
			c.mu.Lock()
			if len(c.entries) >= maxRobotsEntries {
				now := c.now()
				for k, old := range c.entries {
					if now.After(old.expires) {
						delete(c.entries, k)
					}
				}
			}
			c.entries[origin] = entry
			c.mu.Unlock()
			return entry, nil
		})
		if err != nil {
			return false, 0, err
		}
		e = v.(robotsEntry) //nolint:forcetypeassert // the group only returns robotsEntry
	}
	switch {
	case e.nonPublic:
		return false, 0, &StopError{Kind: StopTrap, Reason: TrapNonPublic, URL: u.String(), Err: httpx.ErrNonPublicAddress}
	case e.none:
		// robots.txt could not be read: crawl nothing for now, and say so
		// (unreachable, retried with backoff), not "disallowed".
		return false, 0, &StopError{Kind: StopUnreachable, Reason: "robots_unreachable", URL: u.String()}
	case e.all:
		return true, 0, nil
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	return e.rules.Allowed(path), e.rules.CrawlDelay(), nil
}

func (c *robotsCache) load(ctx context.Context, origin string, limiter *httpx.HostLimiter, interval time.Duration) robotsEntry {
	now := c.now()
	target := origin + "/robots.txt"
	for range 4 { // robots.txt redirects are followed (RFC 9309: at least five; we take four)
		if err := limiter.Wait(ctx, target, interval); err != nil {
			return robotsEntry{none: true, expires: now.Add(time.Minute)}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return robotsEntry{all: true, expires: now.Add(c.ttl)}
		}
		req.Header.Set("User-Agent", c.ua)
		req.Header.Set("Accept", "text/plain,*/*;q=0.5")
		resp, err := c.doer.Do(req)
		if err != nil {
			return robotsEntry{none: true, nonPublic: errors.Is(err, httpx.ErrNonPublicAddress), expires: now.Add(unreachableRobotsTTL)}
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.Header.Get("Location") != "":
			base, _ := url.Parse(target)
			next, perr := base.Parse(resp.Header.Get("Location"))
			if perr != nil {
				return robotsEntry{all: true, expires: now.Add(c.ttl)}
			}
			target = next.String()
			continue
		case resp.StatusCode == http.StatusOK && rerr == nil:
			return robotsEntry{rules: sourceverify.ParseRobots(string(body), c.ua), expires: now.Add(c.ttl)}
		case resp.StatusCode == http.StatusTooManyRequests:
			return robotsEntry{none: true, expires: now.Add(unreachableRobotsTTL)}
		case resp.StatusCode >= 400 && resp.StatusCode < 500:
			// RFC 9309 2.3.1.3: an unavailable robots.txt allows everything.
			return robotsEntry{all: true, expires: now.Add(c.ttl)}
		default:
			return robotsEntry{none: true, expires: now.Add(unreachableRobotsTTL)}
		}
	}
	return robotsEntry{all: true, expires: now.Add(c.ttl)}
}
