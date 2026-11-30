package main

import (
	"context"

	"github.com/pitabwire/util"

	frontiercfg "github.com/stawi-opportunities/opportunities/apps/frontier-worker/config"
	cs "github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
)

// applySettings reads the admin overrides once at start-up and overlays the
// frontier worker's knobs on cfg (they size its dequeue loop and inference
// semaphore, so they apply at the next start). A read failure keeps env and
// defaults.
func applySettings(ctx context.Context, cfg *frontiercfg.Config, p *cs.Provider) {
	if err := p.EnvError(); err != nil {
		util.Log(ctx).WithError(err).Fatal("frontier-worker: invalid crawl setting in env")
	}
	if err := p.Refresh(ctx); err != nil {
		util.Log(ctx).WithError(err).Warn("frontier-worker: crawl settings not loaded; using env and defaults")
	}
	cfg.DequeueBatch = p.Int(cs.KeyFrontierDequeueBatch)
	cfg.MaxAttempts = p.Int(cs.KeyFrontierMaxAttempts)
	cfg.IdleTickSeconds = p.Int(cs.KeyFrontierIdleTick)
	cfg.InferenceMaxConcurrency = p.Int(cs.KeyInferenceMaxConcurrency)
	cfg.IngestMaxPending = int64(p.Int(cs.KeyIngestMaxPending))
	cfg.IngestMaxOldestAge = p.Duration(cs.KeyIngestMaxOldestAge)
	// The values just applied are what this process runs until it restarts.
	p.FreezeStartup()
}
