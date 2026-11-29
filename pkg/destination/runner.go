package destination

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/pitabwire/util"
	"golang.org/x/sync/errgroup"

	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// RunnerConfig bounds the enrichment loop.
type RunnerConfig struct {
	// Interval is the wait between ticks that found less than a full batch.
	Interval time.Duration
	// Batch is how many listings one tick claims.
	Batch int
	// Concurrency is how many listings are enriched at once.
	Concurrency int
	// SeedPerTick bounds how many never-enriched listings join the queue
	// per tick (the backfill rate).
	SeedPerTick int
	// RequeuePerTick bounds how many changed listings are re-queued per tick.
	RequeuePerTick int
}

func (c RunnerConfig) withDefaults() RunnerConfig {
	if c.Interval <= 0 {
		c.Interval = time.Minute
	}
	if c.Batch <= 0 {
		c.Batch = 20
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 4
	}
	if c.SeedPerTick < 0 {
		c.SeedPerTick = 0
	}
	if c.RequeuePerTick < 0 {
		c.RequeuePerTick = 0
	}
	return c
}

// Runner drives the enrichment queue: seed, re-queue changes, claim,
// enrich, save.
type Runner struct {
	store    *Store
	enricher *Enricher
	cfg      RunnerConfig
}

// NewRunner builds a Runner.
func NewRunner(store *Store, enricher *Enricher, cfg RunnerConfig) *Runner {
	return &Runner{store: store, enricher: enricher, cfg: cfg.withDefaults()}
}

// TickResult counts one tick.
type TickResult struct {
	Seeded   int64          `json:"seeded"`
	Requeued int64          `json:"requeued"`
	Claimed  int            `json:"claimed"`
	Outcomes map[string]int `json:"outcomes"`
}

// Tick runs one round. Each listing is leased, so concurrent ticks and
// replicas never enrich the same listing twice.
func (r *Runner) Tick(ctx context.Context) (TickResult, error) {
	res := TickResult{Outcomes: map[string]int{}}
	var err error
	if res.Seeded, err = r.store.Seed(ctx, r.cfg.SeedPerTick); err != nil {
		return res, err
	}
	if res.Requeued, err = r.store.RequeueChanged(ctx, r.cfg.RequeuePerTick); err != nil {
		return res, err
	}
	owner := util.IDString()
	listings, err := r.store.Claim(ctx, owner, r.cfg.Batch)
	if err != nil {
		return res, err
	}
	res.Claimed = len(listings)
	r.enricher.ResetLLMBudget()

	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(r.cfg.Concurrency)
	for _, l := range listings {
		g.Go(func() error {
			out, eerr := r.enricher.Enrich(gctx, l)
			if eerr != nil {
				// Cancelled: the row's lease lapses and a later tick takes it.
				return eerr
			}
			if serr := r.store.Save(gctx, owner, l, out); serr != nil {
				if errors.Is(serr, ErrLostLease) {
					return nil
				}
				util.Log(gctx).WithError(serr).WithField("canonical_id", l.CanonicalID).Warn("destination: save failed")
				return nil
			}
			record(out)
			mu.Lock()
			res.Outcomes[out.Outcome]++
			mu.Unlock()
			return nil
		})
	}
	if werr := g.Wait(); werr != nil && ctx.Err() == nil {
		return res, werr
	}
	return res, ctx.Err()
}

func record(out Result) {
	telemetry.RecordDestinationOutcome(out.Outcome, out.Method())
	if out.Outcome == OutcomeTrap {
		telemetry.RecordDestinationTrap(out.Reason)
	}
	if out.BlockedDomain != "" {
		telemetry.RecordDestinationBlocked(out.BlockedDomain, out.Reason)
	}
}

// Run ticks until ctx ends. A tick that filled its batch is followed at
// once (a backlog is waiting); otherwise the loop waits Interval. A failed
// tick is logged and retried after Interval.
func (r *Runner) Run(ctx context.Context) error {
	for {
		res, err := r.Tick(ctx)
		if ctx.Err() != nil {
			return nil
		}
		log := util.Log(ctx).WithField("seeded", res.Seeded).WithField("requeued", res.Requeued).
			WithField("claimed", res.Claimed).WithField("outcomes", res.Outcomes)
		if err != nil {
			log.WithError(err).Warn("destination enrichment tick failed")
		} else if res.Claimed > 0 {
			log.Info("destination enrichment tick")
		}
		if res.Claimed >= r.cfg.Batch && err == nil {
			continue
		}
		if stats, serr := r.store.Stats(ctx); serr == nil {
			for _, s := range stats {
				telemetry.RecordDestinationBacklog(s.Status, s.Count)
			}
		}
		t := time.NewTimer(r.cfg.Interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
	}
}
