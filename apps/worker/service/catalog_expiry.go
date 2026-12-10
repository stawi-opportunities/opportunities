package service

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// expiryStore is the jobqueue.Store surface the expiry sweep needs.
type expiryStore interface {
	ExpireStale(ctx context.Context, p jobqueue.ExpiryPolicy, now time.Time) ([]jobqueue.SourceExpiry, error)
}

// retentionStore is the jobqueue.Store surface the age retention pass needs.
type retentionStore interface {
	ApplyRetention(ctx context.Context, now time.Time, maxRows int) (jobqueue.RetentionResult, error)
}

// expiryFirstDelayMax caps the randomised delay before the first sweep, so
// replicas restarted together do not sweep at once.
const expiryFirstDelayMax = 5 * time.Minute

// CatalogExpiry periodically takes down listings their source stopped
// showing (jobqueue.Store.ExpireStale). It runs in the dual-DB worker: it
// reads the crawl history on the crawl database and hides listings on the
// product database. Run is a Frame background loop.
type CatalogExpiry struct {
	store    expiryStore
	policy   jobqueue.ExpiryPolicy
	interval time.Duration
	// policyFn and intervalFn, when set, are read before every sweep
	// (runtime settings) instead of policy and interval.
	policyFn   func() jobqueue.ExpiryPolicy
	intervalFn func() time.Duration
	// retention, when set, applies the age retention rule on every sweep
	// (at most retentionMaxRows status changes per sweep).
	retention        retentionStore
	retentionMaxRows int
	// firstDelay and now are seams for tests.
	firstDelay func(time.Duration) time.Duration
	now        func() time.Time
}

// NewCatalogExpiry builds the sweep. A non-positive interval means hourly.
func NewCatalogExpiry(store expiryStore, policy jobqueue.ExpiryPolicy, interval time.Duration) *CatalogExpiry {
	if interval <= 0 {
		interval = time.Hour
	}
	return &CatalogExpiry{
		store: store, policy: policy, interval: interval,
		firstDelay: func(interval time.Duration) time.Duration {
			upper := min(expiryFirstDelayMax, interval)
			if upper <= time.Second {
				return upper
			}
			return time.Duration(rand.Int64N(int64(upper)))
		},
		now: time.Now,
	}
}

// WithRuntime makes the sweep read its policy and interval before every
// sweep, so an admin change applies without a restart. A policy whose mode is
// off skips the sweep (the loop keeps running, so it can be turned back on).
func (c *CatalogExpiry) WithRuntime(policy func() jobqueue.ExpiryPolicy, interval func() time.Duration) *CatalogExpiry {
	c.policyFn, c.intervalFn = policy, interval
	return c
}

// WithRetention also applies the age retention rule
// (jobqueue.Store.ApplyRetention) on every sweep, changing at most maxRows
// listings per sweep (0: no cap).
func (c *CatalogExpiry) WithRetention(r retentionStore, maxRows int) *CatalogExpiry {
	c.retention, c.retentionMaxRows = r, maxRows
	return c
}

func (c *CatalogExpiry) currentPolicy() jobqueue.ExpiryPolicy {
	if c.policyFn != nil {
		return c.policyFn()
	}
	return c.policy
}

func (c *CatalogExpiry) currentInterval() time.Duration {
	if c.intervalFn != nil {
		if d := c.intervalFn(); d > 0 {
			return d
		}
	}
	return c.interval
}

// Run sweeps after a random first delay, then every interval, until ctx is
// cancelled. Errors are logged, never returned (a returned error would stop
// the whole worker).
func (c *CatalogExpiry) Run(ctx context.Context) error {
	timer := time.NewTimer(c.firstDelay(c.currentInterval()))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		c.Sweep(ctx)
		// Re-arm after the sweep: a slow sweep must not queue the next one
		// right behind it.
		timer.Reset(c.currentInterval())
	}
}

// Sweep runs one expiry pass and logs what it did: the age retention rule
// first (its own configuration), then the lineage expiry unless its mode is
// off.
func (c *CatalogExpiry) Sweep(ctx context.Context) {
	c.applyRetention(ctx)
	policy := c.currentPolicy()
	if policy.Mode == jobqueue.ReconcileOff {
		return
	}
	started := c.now()
	results, err := c.store.ExpireStale(ctx, policy, started)
	var expired, would, parked int64
	for _, r := range results {
		expired += r.Expired
		would += r.WouldExpire
		if r.Parked {
			parked++
		}
	}
	telemetry.RecordRetentionExpired(expired)
	log := util.Log(ctx).WithField("mode", string(policy.Mode)).WithField("sources", len(results)).
		WithField("expired", expired).WithField("would_expire", would).WithField("parked_sources", parked).
		WithField("duration", time.Since(started).String())
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Error("catalog expiry: sweep failed")
		}
		return
	}
	if len(results) > 0 {
		log.Info("catalog expiry: sweep complete")
	}
}

// applyRetention runs one age retention pass and logs what it did.
func (c *CatalogExpiry) applyRetention(ctx context.Context) {
	if c.retention == nil {
		return
	}
	started := c.now()
	res, err := c.retention.ApplyRetention(ctx, started, c.retentionMaxRows)
	telemetry.RecordAgeRetention(res.Expired, res.Revived)
	log := util.Log(ctx).WithField("expired", res.Expired).WithField("revived", res.Revived).
		WithField("capped", res.Capped).WithField("duration", time.Since(started).String())
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Error("listing retention: pass failed")
		}
		return
	}
	if res.Expired > 0 || res.Revived > 0 {
		log.Info("listing retention: pass complete")
	}
}
