package recipe

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// DefaultHostInterval is the default spacing between two requests a recipe
// crawl makes to one host (listing, detail and sitemap fetches alike) when
// the crawler is not configured otherwise.
const DefaultHostInterval = time.Second

// HostLimiter spaces requests per host. One limiter is shared by every
// recipe crawl in the process, so two sources on the same host (or many
// slices of one source) do not multiply its request rate.
type HostLimiter struct {
	interval time.Duration

	mu    sync.Mutex
	hosts map[string]*rate.Limiter
}

// NewHostLimiter builds a limiter allowing one request per interval per host.
// A zero interval only applies the per-recipe delay_ms floors.
func NewHostLimiter(interval time.Duration) *HostLimiter {
	return &HostLimiter{interval: max(interval, 0), hosts: map[string]*rate.Limiter{}}
}

// Wait blocks until a request to rawURL's host is allowed, spacing requests
// to that host by at least the limiter's interval and minInterval. A host
// once asked to slow down (a recipe's delay_ms) stays at the slower rate.
func (l *HostLimiter) Wait(ctx context.Context, rawURL string, minInterval time.Duration) error {
	iv := max(l.interval, minInterval)
	if iv <= 0 {
		return nil
	}
	host := hostKey(rawURL)
	l.mu.Lock()
	lim, ok := l.hosts[host]
	limit := rate.Every(iv)
	switch {
	case !ok:
		lim = rate.NewLimiter(limit, 1)
		l.hosts[host] = lim
	case limit < lim.Limit():
		lim.SetLimit(limit)
	}
	l.mu.Unlock()
	if err := lim.Wait(ctx); err != nil {
		return fmt.Errorf("recipe: wait for host %s: %w", host, err)
	}
	return nil
}

func hostKey(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	return strings.ToLower(u.Host)
}

// minInterval is the spacing a recipe asks for: its delay_ms, never below the
// crawler's default.
func minInterval(p Pagination, base time.Duration) time.Duration {
	return max(time.Duration(p.DelayMs)*time.Millisecond, base)
}

// Option configures an Executor.
type Option func(*Executor)

// WithHostLimiter makes the executor's fetches wait on a shared per-host
// limiter. Without it only the recipe's delay_ms spaces requests.
func WithHostLimiter(l *HostLimiter) Option {
	return func(e *Executor) {
		if l != nil {
			e.limiter = l
		}
	}
}

// WithDeadline is the crawl slice's deadline. Checked between detail fetches,
// so a slow listing page ends the slice on time and is repeated in the next
// slice instead of overrunning it.
func WithDeadline(t time.Time) Option {
	return func(e *Executor) { e.deadline = t }
}

func (e *Executor) pastDeadline() bool {
	return !e.deadline.IsZero() && time.Now().After(e.deadline)
}
