package httpx

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// limiterIdleTTL: a host unused for this long is dropped from the limiter
// (its next request starts a fresh, immediately-allowed limiter).
const limiterIdleTTL = 30 * time.Minute

// limiterSweepEvery bounds how often Wait sweeps idle hosts.
const limiterSweepEvery = time.Minute

// HostLimiter spaces requests per host. One limiter is shared by every crawl
// in a process, so two sources on one host (or many slices of one source) do
// not multiply its request rate. Idle hosts are pruned.
type HostLimiter struct {
	interval time.Duration

	mu        sync.Mutex
	hosts     map[string]*hostEntry
	lastSweep time.Time
	now       func() time.Time
	onGrant   func(host string, at time.Time)
}

type hostEntry struct {
	lim      *rate.Limiter
	lastUsed time.Time
}

// NewHostLimiter allows one request per interval per host. A zero interval
// only applies the per-request minimum intervals callers pass to Wait.
func NewHostLimiter(interval time.Duration) *HostLimiter {
	return &HostLimiter{interval: max(interval, 0), hosts: map[string]*hostEntry{}, now: time.Now}
}

// OnGrant registers f to be told, for every request Wait lets through, the
// host and the time its slot was scheduled for. Scheduled times are what the
// limiter guarantees (spaced by the interval); when a goroutine actually wakes
// up after its slot is the scheduler's business. Set it before use.
func (l *HostLimiter) OnGrant(f func(host string, at time.Time)) {
	l.mu.Lock()
	l.onGrant = f
	l.mu.Unlock()
}

// Interval is the limiter's base spacing.
func (l *HostLimiter) Interval() time.Duration { return l.interval }

// Wait blocks until a request to rawURL's host is allowed: requests to one
// host are spaced by at least the limiter's interval and minInterval. A host
// once asked to slow down stays at the slower rate until it is pruned.
func (l *HostLimiter) Wait(ctx context.Context, rawURL string, minInterval time.Duration) error {
	if l == nil {
		return nil
	}
	iv := max(l.interval, minInterval)
	if iv <= 0 {
		return nil
	}
	host := hostKey(rawURL)
	limit := rate.Every(iv)

	l.mu.Lock()
	now := l.now()
	if now.Sub(l.lastSweep) >= limiterSweepEvery {
		for h, e := range l.hosts {
			if now.Sub(e.lastUsed) > limiterIdleTTL {
				delete(l.hosts, h)
			}
		}
		l.lastSweep = now
	}
	e, ok := l.hosts[host]
	switch {
	case !ok:
		e = &hostEntry{lim: rate.NewLimiter(limit, 1)}
		l.hosts[host] = e
	case limit < e.lim.Limit():
		e.lim.SetLimit(limit)
	}
	e.lastUsed = now
	// rate.Limiter.Wait, spelled out so the slot's scheduled time is known,
	// and reserved under l.mu: Wait reads the clock before taking the
	// limiter's own lock, so two concurrent callers can reserve with
	// out-of-order times and land slots a few µs closer than the interval.
	if err := ctx.Err(); err != nil {
		l.mu.Unlock()
		return fmt.Errorf("httpx: wait for host %s: %w", host, err)
	}
	start := time.Now()
	r := e.lim.ReserveN(start, 1)
	onGrant := l.onGrant
	l.mu.Unlock()
	if !r.OK() {
		return fmt.Errorf("httpx: wait for host %s: limiter refused the request", host)
	}
	delay := r.DelayFrom(start)
	if dl, ok := ctx.Deadline(); ok && start.Add(delay).After(dl) {
		r.CancelAt(start)
		return fmt.Errorf("httpx: wait for host %s: %w", host, context.DeadlineExceeded)
	}
	if delay > 0 {
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			r.Cancel()
			return fmt.Errorf("httpx: wait for host %s: %w", host, ctx.Err())
		case <-t.C:
		}
	}
	if onGrant != nil {
		onGrant(host, start.Add(delay))
	}
	return nil
}

// SlowDown spaces requests to rawURL's host by at least iv from now on
// (a host's robots.txt Crawl-delay), without reserving a request. It never
// speeds a host up.
func (l *HostLimiter) SlowDown(rawURL string, iv time.Duration) {
	if l == nil || iv <= 0 || iv <= l.interval {
		return
	}
	host := hostKey(rawURL)
	limit := rate.Every(iv)
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.hosts[host]
	switch {
	case !ok:
		l.hosts[host] = &hostEntry{lim: rate.NewLimiter(limit, 1), lastUsed: l.now()}
	case limit < e.lim.Limit():
		e.lim.SetLimit(limit)
	}
}

// slowHost applies a host's Crawl-delay to the limiter the caller paces
// with (WithHostLimit); without one there is nothing to slow.
func slowHost(ctx context.Context, rawURL string, iv time.Duration) {
	if hl, ok := ctx.Value(hostLimitKey{}).(hostLimit); ok {
		hl.l.SlowDown(rawURL, iv)
	}
}

func (l *HostLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.hosts)
}

func hostKey(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	return strings.ToLower(u.Host)
}

type hostLimitKey struct{}

type hostLimit struct {
	l           *HostLimiter
	minInterval time.Duration
}

// WithHostLimit makes Client.Get pace its retry attempts through l (the
// caller waits on l for the first attempt itself). Without it the client's
// retries are paced only by its own backoff and Retry-After.
func WithHostLimit(ctx context.Context, l *HostLimiter, minInterval time.Duration) context.Context {
	if l == nil {
		return ctx
	}
	return context.WithValue(ctx, hostLimitKey{}, hostLimit{l: l, minInterval: minInterval})
}

func waitRetryLimit(ctx context.Context, rawURL string) error {
	hl, ok := ctx.Value(hostLimitKey{}).(hostLimit)
	if !ok {
		return nil
	}
	return hl.l.Wait(ctx, rawURL, hl.minInterval)
}
