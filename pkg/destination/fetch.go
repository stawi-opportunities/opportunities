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

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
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
	// RobotsDoer reads robots.txt. It follows redirects (RFC 9309 asks for
	// at least five), so production passes httpx.NewPublicClient. Nil uses
	// the page doer.
	RobotsDoer HTTPDoer
	// RateLimitCooldown is the shortest time a host that answered 429 is
	// left alone (a longer Retry-After wins, up to MaxRateLimitCooldown).
	RateLimitCooldown time.Duration
	// MaxRateLimitCooldown caps the cooldown a Retry-After can ask for.
	MaxRateLimitCooldown time.Duration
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
	if c.RateLimitCooldown <= 0 {
		c.RateLimitCooldown = 5 * time.Minute
	}
	if c.MaxRateLimitCooldown <= 0 {
		c.MaxRateLimitCooldown = time.Hour
	}
	c.MaxRateLimitCooldown = max(c.MaxRateLimitCooldown, c.RateLimitCooldown)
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
	StopTrap   = "trap"
	StopRobots = "robots"
	// StopTerms: the host's terms of use forbid automated collection
	// (crawlpolicy.TermsForbidden).
	StopTerms       = "terms"
	StopUnreachable = "unreachable"
	// StopRateLimited: the host answered 429 (the page or its robots.txt),
	// or is still cooling down from one. Nothing is requested from it until
	// the cooldown ends.
	StopRateLimited = "rate_limited"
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
	Kind   string // StopTrap, StopRobots, StopTerms, StopUnreachable or StopRateLimited
	Reason string
	URL    string
	// RetryAfter is how long the host asked to be left alone (StopRateLimited).
	RetryAfter time.Duration
	Err        error
}

func (e *StopError) Error() string {
	msg := fmt.Sprintf("destination: %s (%s) at %s", e.Kind, e.Reason, e.URL)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *StopError) Unwrap() error { return e.Err }

// Fetcher fetches pages hop by hop under the crawler's politeness rules:
// the same crawl policy as every crawl request (httpx.Client.CheckPolicy:
// terms deny list, robots.txt through pkg/robots, Crawl-delay), the shared
// per-host limiter, the crawler's own User-Agent and a per-host cooldown
// after a 429.
type Fetcher struct {
	doer    HTTPDoer
	cfg     FetchConfig
	limiter *httpx.HostLimiter
	policy  *httpx.Client
	now     func() time.Time

	mu       sync.Mutex
	cooldown map[string]time.Time // host -> end of its 429 cooldown
	// nonPublic: hosts whose robots.txt dial hit the public-address guard.
	nonPublic map[string]bool
}

// guardDoer reads robots.txt and remembers the hosts that resolve to a
// non-public address, so they end as a trap rather than an unreachable
// robots.txt retried for days.
type guardDoer struct {
	next HTTPDoer
	f    *Fetcher
}

func (g guardDoer) Do(req *http.Request) (*http.Response, error) {
	resp, err := g.next.Do(req)
	if err != nil && errors.Is(err, httpx.ErrNonPublicAddress) {
		g.f.mu.Lock()
		if len(g.f.nonPublic) >= maxCooldownHosts {
			clear(g.f.nonPublic)
		}
		g.f.nonPublic[strings.ToLower(req.URL.Host)] = true
		g.f.mu.Unlock()
	}
	return resp, err //nolint:wrapcheck // a transparent doer
}

func (f *Fetcher) isNonPublic(host string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nonPublic[host]
}

// maxCooldownHosts bounds the cooldown map; expired entries are swept past it.
const maxCooldownHosts = 10000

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
	robotsDoer := cfg.RobotsDoer
	if robotsDoer == nil {
		robotsDoer = doer
	}
	f := &Fetcher{doer: doer, cfg: cfg, limiter: limiter, now: time.Now,
		cooldown: map[string]time.Time{}, nonPublic: map[string]bool{}}
	f.policy = httpx.NewClientFromDoer(guardDoer{next: robotsDoer, f: f}, cfg.UserAgent).
		RespectRobots(robots.WithTTL(cfg.RobotsTTL))
	return f
}

// coolingDown returns how long host is still left alone after a 429.
func (f *Fetcher) coolingDown(host string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	until, ok := f.cooldown[host]
	if !ok {
		return 0
	}
	left := until.Sub(f.now())
	if left <= 0 {
		delete(f.cooldown, host)
		return 0
	}
	return left
}

// rateLimited records a 429 from host: it is left alone for the cooldown
// (or its Retry-After, capped), and the shared limiter spaces its requests
// further, so the crawl slows on that host too.
func (f *Fetcher) rateLimited(rawURL, host string, retryAfter time.Duration) time.Duration {
	wait := min(max(retryAfter, f.cfg.RateLimitCooldown), f.cfg.MaxRateLimitCooldown)
	f.mu.Lock()
	now := f.now()
	if len(f.cooldown) >= maxCooldownHosts {
		for h, until := range f.cooldown {
			if !now.Before(until) {
				delete(f.cooldown, h)
			}
		}
	}
	if until := now.Add(wait); until.After(f.cooldown[host]) {
		f.cooldown[host] = until
	}
	f.mu.Unlock()
	f.limiter.SlowDown(rawURL, max(2*f.cfg.HostInterval, min(retryAfter, robots.MaxCrawlDelay)))
	return wait
}

// checkPolicy applies the crawl policy to one hop before it is requested.
func (f *Fetcher) checkPolicy(ctx context.Context, u *url.URL) error {
	target := u.String()
	host := strings.ToLower(u.Host)
	if left := f.coolingDown(host); left > 0 {
		return &StopError{Kind: StopRateLimited, Reason: "cooldown", URL: target, RetryAfter: left}
	}
	// The robots.txt read (and its Crawl-delay) is paced by, and slows, the
	// shared limiter.
	err := f.policy.CheckPolicy(httpx.WithHostLimit(ctx, f.limiter, f.cfg.HostInterval), target)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, crawlpolicy.ErrTermsForbidden):
		return &StopError{Kind: StopTerms, Reason: "terms_forbidden", URL: target, Err: err}
	case errors.Is(err, robots.ErrDisallowed):
		return &StopError{Kind: StopRobots, Reason: "disallowed", URL: target, Err: err}
	case errors.Is(err, crawlpolicy.ErrRateLimited):
		wait := f.rateLimited(target, host, 0)
		return &StopError{Kind: StopRateLimited, Reason: "robots_429", URL: target, RetryAfter: wait, Err: err}
	case f.isNonPublic(host):
		return &StopError{Kind: StopTrap, Reason: TrapNonPublic, URL: target, Err: httpx.ErrNonPublicAddress}
	default:
		// robots.txt could not be read: crawl nothing from the host for now
		// (RFC 9309 2.3.1.4), retried with backoff.
		return &StopError{Kind: StopUnreachable, Reason: "robots_unreachable", URL: target, Err: err}
	}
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

		if err := f.checkPolicy(ctx, u); err != nil {
			return nil, err
		}
		// A Crawl-delay read above has already slowed the host's limiter.
		if err := f.limiter.Wait(ctx, u.String(), f.cfg.HostInterval); err != nil {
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
		if resp.StatusCode == http.StatusTooManyRequests {
			ra := httpx.ParseRetryAfter(resp.Header.Get("Retry-After"), f.now())
			wait := f.rateLimited(u.String(), strings.ToLower(u.Host), ra)
			return nil, &StopError{Kind: StopRateLimited, Reason: "http_429", URL: u.String(), RetryAfter: wait}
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
