// Package backoff computes retry delays for work whose attempt count is
// persisted (queue rows, outbox rows, frontier URLs) or held by a retry loop.
//
// cenkalti/backoff (already in the module graph) is a stateful iterator: it
// cannot answer "how long after attempt N" for a row loaded from the
// database, which is what every caller here needs. This package is the one
// stateless implementation, so no retry path keeps its own unjittered
// 2^n formula.
package backoff

import (
	"math/rand/v2"
	"time"
)

// int64N is the random source. Tests replace it to pin the jitter.
var int64N = rand.Int64N //nolint:gosec // jitter, not security

// Exponential returns base * 2^(attempt-1), capped at limit. attempt < 1 is
// treated as 1. A non-positive limit means "no delay allowed" (the cap is
// zero), not "uncapped": callers that configure MaxBackoff == 0 get an
// immediate retry, as they always have. Pass a large limit to leave the
// delay effectively uncapped.
func Exponential(base, limit time.Duration, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if base <= 0 || limit <= 0 {
		return 0
	}
	d := base
	for i := 1; i < attempt; i++ {
		if d >= limit {
			return limit
		}
		if d > time.Duration(1<<62)/2 { // next doubling would overflow
			return capAt(time.Duration(1<<62), limit)
		}
		d *= 2
	}
	return capAt(d, limit)
}

func capAt(d, limit time.Duration) time.Duration {
	if d > limit {
		return limit
	}
	return d
}

// Jitter spreads d uniformly over [d/2, d] ("equal jitter"). Retries that
// failed together no longer come due together, yet every retry still waits
// at least half its backoff. Full jitter ([0, d]) is avoided on purpose: on a
// polled queue it can make a failed row due again at once, which defeats the
// backoff for the very rows that are failing.
func Jitter(d time.Duration) time.Duration {
	if d <= 1 {
		return d
	}
	half := d / 2
	return d - half + time.Duration(int64N(int64(half)+1))
}

// Jittered is Jitter(Exponential(base, limit, attempt)): the delay before the
// retry that follows attempt. It never exceeds limit.
func Jittered(base, limit time.Duration, attempt int) time.Duration {
	return Jitter(Exponential(base, limit, attempt))
}
