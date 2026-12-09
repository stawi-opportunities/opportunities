// Package httpx provides a resilient HTTP client with automatic retries,
// exponential backoff, and jitter for use by connector implementations.
package httpx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

const (
	maxAttempts    = 5
	defaultTimeout = 30 * time.Second
	baseBackoff    = 200 * time.Millisecond
	backoffFactor  = 2.0
	maxBackoff     = 30 * time.Second
	jitterFraction = 0.3 // ±30 % of computed backoff

	// overallBudget caps the whole retry sequence when the caller's
	// ctx carries no deadline. Without it, 5 attempts × per-attempt
	// client timeout + backoff can approach ~220s, hanging the worker.
	overallBudget = 90 * time.Second

	// maxRetryAfter is the longest Retry-After the client waits out in
	// line. A longer one ends the retries with the 429 so the caller (the
	// crawl) yields and comes back later instead of holding a slice.
	maxRetryAfter = 30 * time.Second

	// maxRetryAfterHeader clamps a parsed Retry-After before it becomes a
	// Duration (a huge delay-seconds would overflow the multiply).
	maxRetryAfterHeader = 24 * time.Hour
)

// HTTPDoer is the minimal http.Client surface this package exercises.
// Frame's HTTPClientManager.Client(ctx) satisfies it; tests use stdlib.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client is a resilient HTTP client that retries on transient failures.
type Client struct {
	http      HTTPDoer
	userAgent string
	// robots, when set, refuses URLs the host's robots.txt disallows for
	// userAgent (RespectRobots).
	robots *robots.Cache
	// secrets holds the API credentials recipes may name by reference
	// (credentials.go); usajobsContact is the email registered with the
	// USAJOBS key (WithUSAJobs).
	secrets        map[string]string
	usajobsContact string
	// reliefWebAppName is the appname ReliefWeb approved for the crawler,
	// set on every request to its jobs API (WithReliefWebAppName).
	reliefWebAppName string
}

// RespectRobots makes every request check the host's robots.txt for the
// client's User-Agent first (fetched once per host and cached, see
// robots.Cache). A disallowed URL fails with robots.ErrDisallowed and is
// never requested. Only the requested URL is checked, not redirect hops.
// Returns the receiver for chaining.
func (c *Client) RespectRobots(opts ...robots.Option) *Client {
	c.robots = robots.NewCache(c.fetchRobots, c.userAgent, opts...)
	return c
}

// fetchRobots reads a robots.txt once, identifying honestly, without the
// robots gate or retries (the cache decides what a failure means).
func (c *Client) fetchRobots(ctx context.Context, robotsURL string) ([]byte, int, error) {
	// Paced like any other request to the host when the caller supplied a
	// limiter (WithHostLimit).
	if err := waitRetryLimit(ctx, robotsURL); err != nil {
		return nil, 0, err
	}
	// A 429 is the host asking the crawler to slow down (Workday answers a
	// burst that way, robots.txt included): back off with jitter, honouring
	// Retry-After, and ask again a few times before the cache records the
	// host as rate-limited for a while.
	var (
		body   []byte
		status int
		err    error
	)
	for attempt := 0; attempt < robotsRateLimitAttempts; attempt++ {
		var hdr http.Header
		body, status, hdr, err = c.doRequest(ctx, http.MethodGet, robotsURL, nil, nil)
		if err != nil || status != http.StatusTooManyRequests || attempt == robotsRateLimitAttempts-1 {
			break
		}
		wait := computeBackoff(attempt + 1)
		if hdr != nil {
			wait = max(wait, min(parseRetryAfter(hdr.Get("Retry-After"), time.Now()), robotsMaxRetryAfter))
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(wait):
		}
		if err := waitRetryLimit(ctx, robotsURL); err != nil {
			return nil, 0, err
		}
	}
	return body, status, err
}

const (
	// robotsRateLimitAttempts is how often a robots.txt answering 429 is
	// asked for in one go.
	robotsRateLimitAttempts = 3
	// robotsMaxRetryAfter caps the Retry-After honoured within one robots.txt
	// read; a longer one is left to the cache's rate-limited period.
	robotsMaxRetryAfter = 30 * time.Second
)

// checkRobots returns robots.ErrDisallowed (wrapped) for a URL the host
// forbids; nil when robots are not enforced or the URL is allowed.
func (c *Client) checkRobots(ctx context.Context, url string) error {
	if c.robots == nil || c.robotsExempt(url) {
		return nil
	}
	ok, err := c.robots.Allowed(ctx, url)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s: %w", url, robots.ErrDisallowed)
	}
	// Honour the host's Crawl-delay (capped at robots.MaxCrawlDelay) from
	// the next request on: the limiter the caller paces with slows down.
	if d := c.robots.CrawlDelay(ctx, url); d > 0 {
		slowHost(ctx, url, d)
	}
	return nil
}

// CheckPolicy applies the crawl policy to url without requesting it: the
// terms deny list (crawlpolicy.ErrTermsForbidden), then, with
// RespectRobots, the host's robots.txt (robots.ErrDisallowed,
// robots.ErrUnreachable, robots.ErrRateLimited) and its Crawl-delay, which
// slows the limiter ctx carries (WithHostLimit). Callers that issue their
// own requests, such as a redirect walker checking every hop, use it
// before each request.
func (c *Client) CheckPolicy(ctx context.Context, url string) error {
	if err := checkTerms(url); err != nil {
		return err
	}
	return c.checkRobots(ctx, url)
}

// ParseRetryAfter reads a Retry-After header value (delay-seconds or an
// HTTP-date) relative to now; missing, malformed or past values are 0.
func ParseRetryAfter(v string, now time.Time) time.Duration { return parseRetryAfter(v, now) }

// checkTerms refuses, for every client and every caller (crawler, frontier,
// admin tests, dry runs), a URL on a board whose terms forbid automated
// collection.
func checkTerms(url string) error {
	if crawlpolicy.TermsForbidden(url) {
		return fmt.Errorf("%s: %w", url, crawlpolicy.ErrTermsForbidden)
	}
	return nil
}

// NewClient creates a Client with the given request timeout and User-Agent
// over a Frame client with no address guard — for CLIs and tests that do not
// fetch untrusted URLs. Crawl paths use NewClientFromDoer(NewPublicClient(…)).
func NewClient(timeout time.Duration, userAgent string) *Client {
	return &Client{http: thirdPartyClient(timeout, nil), userAgent: userAgent}
}

// NewClientFromDoer wraps an HTTP doer (typically NewPublicClient) with the
// retry/backoff policy. The supplied client owns request timeouts. A nil
// doer gets a Frame client with defaultTimeout.
func NewClientFromDoer(doer HTTPDoer, userAgent string) *Client {
	if doer == nil {
		doer = thirdPartyClient(defaultTimeout, nil)
	}
	return &Client{http: doer, userAgent: userAgent}
}

// applyHeaders sets the outgoing request headers: the crawler's own
// User-Agent (it always identifies as the bot it is; there is no browser
// emulation), then the caller's per-request headers.
//
// Callers (recipes, connectors) cannot change the crawler's identity: a
// User-Agent or Sec-* (browser client hint / fetch metadata) header they
// pass is dropped.
func (c *Client) applyHeaders(req *http.Request, headers map[string]string) {
	for k, v := range headers {
		if IdentityHeader(k) {
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", c.userAgent)
}

// IdentityHeader reports whether a header names the client's identity
// (User-Agent, Sec-*), which only the crawler itself sets.
func IdentityHeader(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "user-agent" || strings.HasPrefix(n, "sec-")
}

// Get performs a GET request to url, attaching any extra headers supplied.
// It retries up to 5 times on HTTP 429 or 5xx responses, using exponential
// backoff with jitter between attempts. The raw response body, HTTP status
// code, and any error are returned.
func (c *Client) Get(ctx context.Context, url string, headers map[string]string) ([]byte, int, error) {
	return c.send(ctx, http.MethodGet, url, nil, headers)
}

// Post performs a POST of body to url with the same retries, pacing and
// robots gate as Get. For read-only query endpoints (an ATS job search),
// where a repeated request is harmless.
func (c *Client) Post(ctx context.Context, url string, body []byte, headers map[string]string) ([]byte, int, error) {
	return c.send(ctx, http.MethodPost, url, body, headers)
}

func (c *Client) send(ctx context.Context, method, url string, reqBody []byte, headers map[string]string) ([]byte, int, error) {
	// Credentials first: a request naming one that is not configured, or
	// that is bound to another host, is never sent (not even robots.txt).
	headers, err := c.resolveSecrets(url, headers)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", url, err)
	}
	if url, err = c.withReliefWebAppName(url); err != nil {
		return nil, 0, err
	}
	if err := checkTerms(url); err != nil {
		return nil, 0, err
	}
	if !c.usajobsAuthorized(url, headers) {
		if err := c.checkRobots(ctx, url); err != nil {
			return nil, 0, err
		}
	}
	// Bound the whole retry sequence. If the caller already set a
	// deadline we respect it; otherwise impose overallBudget so the
	// 5-attempt loop can't run unboundedly (~220s worst case).
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, overallBudget)
		defer cancel()
	}

	var (
		lastStatus int
		lastErr    error
		retryAfter time.Duration
	)

	for attempt := 0; attempt < maxAttempts; attempt++ {
		// Abort the retry loop as soon as the overall budget / caller
		// ctx is exhausted, rather than starting another attempt.
		if err := ctx.Err(); err != nil {
			return nil, lastStatus, err
		}
		if attempt > 0 {
			// Never retry sooner than the server's Retry-After.
			wait := max(computeBackoff(attempt), retryAfter)
			select {
			case <-ctx.Done():
				return nil, lastStatus, ctx.Err()
			case <-time.After(wait):
			}
			// Retries are requests too: pace them per host when the
			// caller supplied a limiter (WithHostLimit).
			if err := waitRetryLimit(ctx, url); err != nil {
				return nil, lastStatus, err
			}
		}

		body, status, hdr, err := c.doRequest(ctx, method, url, reqBody, headers)
		var ra time.Duration
		if hdr != nil {
			ra = parseRetryAfter(hdr.Get("Retry-After"), time.Now())
		}
		if errors.Is(err, ErrExemptRedirect) || errors.Is(err, crawlpolicy.ErrTermsForbidden) {
			// A refused redirect is the site's answer, not a network fault.
			return nil, status, err
		}
		if err != nil {
			// Network-level error — retry.
			lastErr = err
			lastStatus = 0
			retryAfter = 0
			continue
		}

		if !shouldRetry(status) {
			return body, status, nil
		}

		// Retryable HTTP status — drain body and retry.
		lastStatus = status
		lastErr = fmt.Errorf("retryable HTTP status %d", status)
		retryAfter = ra
		if retryAfter > maxRetryAfter {
			return nil, status, fmt.Errorf("%s: HTTP %d, Retry-After %s exceeds %s: %w",
				url, status, retryAfter, maxRetryAfter, rateLimitedErr(status, lastErr))
		}
	}

	return nil, lastStatus, fmt.Errorf("all %d attempts failed for %s: %w", maxAttempts, url, rateLimitedErr(lastStatus, lastErr))
}

// rateLimitedErr marks a final 429 as crawlpolicy.ErrRateLimited, so the
// crawl backs off instead of failing.
func rateLimitedErr(status int, err error) error {
	if status == http.StatusTooManyRequests {
		return fmt.Errorf("%w: %w", crawlpolicy.ErrRateLimited, err)
	}
	return err
}

// parseRetryAfter reads a Retry-After header: delay-seconds or an HTTP-date.
// Missing, malformed or past values are 0.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		if secs >= int64(maxRetryAfterHeader/time.Second) {
			return maxRetryAfterHeader
		}
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil && at.After(now) {
		return min(at.Sub(now), maxRetryAfterHeader)
	}
	return 0
}

// doRequest performs one request without retries or the robots gate.
func (c *Client) doRequest(ctx context.Context, method, url string, reqBody []byte, headers map[string]string) ([]byte, int, http.Header, error) {
	var rd io.Reader
	if reqBody != nil {
		rd = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("build request: %w", err)
	}

	c.applyHeaders(req, headers)
	if c.usajobsAuthorized(url, headers) {
		// USAJOBS requires the email registered with the key as the
		// User-Agent of an authorised Search API request (WithUSAJobs).
		req.Header.Set("User-Agent", c.usajobsContact)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("do request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// Whatever doer is used: a robots-exempt request answered from
	// somewhere the exemption does not cover is not used.
	if resp.Request != nil && resp.Request.URL != nil && (exemptURL(url) && !exemptURL(resp.Request.URL.String()) ||
		req.URL != nil && leavesCredentialHost(req.URL, resp.Request.URL)) {
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("%s: %w", url, ErrExemptRedirect)
	}

	// 32MB cap. Single-page ATS APIs return the whole board in one JSON
	// response — boards.greenhouse.io/coupang measures 14.5MB with
	// content=true. A body over the cap is an error (ErrBodyTooLarge), never
	// silently cut: a truncated body would surface as a confusing decode
	// failure or a partial page. Go's transport negotiates and undoes gzip
	// itself, so the cap applies to the decoded body.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("read body: %w", err)
	}
	if len(raw) > maxBodyBytes {
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("%s: %w (over %d bytes)", url, ErrBodyTooLarge, maxBodyBytes)
	}
	body := raw

	return body, resp.StatusCode, resp.Header, nil
}

// maxBodyBytes bounds a single response body read.
const maxBodyBytes = 32 * 1024 * 1024

// ErrBodyTooLarge is a response body over maxBodyBytes.
var ErrBodyTooLarge = errors.New("httpx: response body too large")

// Verify checks whether url is reachable without downloading the body. It
// tries HEAD first and falls back to a GET with a Range: bytes=0-0 header for
// hosts that reject HEAD (Cloudflare's bot gateway is a common culprit). The
// returned status is the best observed status across both attempts; a zero
// status with a non-nil error means the request never reached a server.
//
// This is deliberately single-shot (no retries) and uses a short timeout —
// the scheduler calls it before every crawl dispatch, and we don't want a
// slow probe to hold up the queue.
func (c *Client) Verify(ctx context.Context, url string) (int, error) {
	if err := checkTerms(url); err != nil {
		return 0, err
	}
	if err := c.checkRobots(ctx, url); err != nil {
		return 0, err
	}
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	for _, method := range []string{http.MethodHead, http.MethodGet} {
		req, err := http.NewRequestWithContext(vctx, method, url, nil)
		if err != nil {
			return 0, fmt.Errorf("build %s request: %w", method, err)
		}
		// Probe with the same identity we'll crawl with — a gateway that
		// would 403 the real fetch should 403 the probe too, not pass it.
		extra := map[string]string(nil)
		if method == http.MethodGet {
			extra = map[string]string{"Range": "bytes=0-0"}
		}
		c.applyHeaders(req, extra)

		resp, err := c.http.Do(req)
		if err != nil {
			// Network-level failure on HEAD — try GET before giving up.
			if method == http.MethodHead {
				continue
			}
			return 0, err
		}
		_ = resp.Body.Close()

		// 4xx/5xx on HEAD is common (method not allowed, anti-bot), so
		// only treat the HEAD response as definitive when it's a 2xx/3xx
		// or 401/403 (which mean the host is up). Otherwise, try GET.
		if method == http.MethodHead {
			switch {
			case resp.StatusCode >= 200 && resp.StatusCode < 400:
				return resp.StatusCode, nil
			case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
				return resp.StatusCode, nil
			default:
				continue
			}
		}
		return resp.StatusCode, nil
	}

	return 0, fmt.Errorf("verify %s: no successful probe", url)
}

// shouldRetry reports whether the HTTP status code warrants a retry.
func shouldRetry(status int) bool {
	return status == http.StatusTooManyRequests || (status >= 500 && status < 600)
}

// computeBackoff returns the sleep duration for the given (1-based) retry
// attempt using exponential backoff capped at maxBackoff, plus random jitter.
func computeBackoff(attempt int) time.Duration {
	backoff := float64(baseBackoff)
	for i := 1; i < attempt; i++ {
		backoff *= backoffFactor
		if time.Duration(backoff) > maxBackoff {
			backoff = float64(maxBackoff)
			break
		}
	}

	// Add ±jitterFraction of the backoff as jitter.
	jitter := backoff * jitterFraction * (rand.Float64()*2 - 1) //nolint:gosec
	result := time.Duration(backoff + jitter)
	if result < 0 {
		result = 0
	}
	return result
}
