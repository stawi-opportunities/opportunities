package recipe

import (
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
)

// DefaultHostInterval is the default spacing between two requests a recipe
// crawl makes to one host (listing, detail and sitemap fetches alike) when
// the crawler is not configured otherwise.
const DefaultHostInterval = time.Second

// HostLimiter spaces requests per host (httpx.HostLimiter): one shared by
// every recipe crawl in the process. The client's own retries wait on it too
// (the executor passes it down with httpx.WithHostLimit).
type HostLimiter = httpx.HostLimiter

// NewHostLimiter builds a limiter allowing one request per interval per host.
// A zero interval only applies the per-recipe delay_ms floors.
func NewHostLimiter(interval time.Duration) *HostLimiter { return httpx.NewHostLimiter(interval) }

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
