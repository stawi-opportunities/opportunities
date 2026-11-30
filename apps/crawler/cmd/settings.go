package main

import (
	"context"

	"github.com/pitabwire/util"

	crawlerconfig "github.com/stawi-opportunities/opportunities/apps/crawler/config"
	"github.com/stawi-opportunities/opportunities/apps/crawler/service"
	cs "github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
)

// loadSettings reads the admin overrides once at start-up. A failure is
// logged and the crawler starts on env and defaults; the provider loop
// retries.
func loadSettings(ctx context.Context, p *cs.Provider) {
	if err := p.EnvError(); err != nil {
		util.Log(ctx).WithError(err).Fatal("crawler: invalid crawl setting in env")
	}
	if err := p.Refresh(ctx); err != nil {
		util.Log(ctx).WithError(err).Warn("crawler: crawl settings not loaded; using env and defaults until the next refresh")
	}
}

// applyRestartSettings overlays the start-up-only settings on cfg: they size
// things built once (the inference semaphore, the host limiter, the run
// lease, the ingest admitter).
func applyRestartSettings(cfg *crawlerconfig.CrawlerConfig, p *cs.Provider) {
	cfg.CrawlRunWatchdogBatch = p.Int(cs.KeyCrawlRunWatchdogBatch)
	cfg.CrawlRunStuckMaxAttempts = p.Int(cs.KeyCrawlRunStuckAttempts)
	cfg.CrawlSliceMaxSeconds = p.Int(cs.KeyCrawlSliceMaxSeconds)
	cfg.CrawlHostInterval = p.Duration(cs.KeyCrawlHostInterval)
	cfg.IngestMaxPending = int64(p.Int(cs.KeyIngestMaxPending))
	cfg.IngestMaxOldestAge = p.Duration(cs.KeyIngestMaxOldestAge)
	cfg.RecipeRegenRejectRate = p.Float(cs.KeyRecipeRegenRejectRate)
	cfg.RecipeRegenMinPages = p.Int(cs.KeyRecipeRegenMinPages)
	cfg.RecipePassThreshold = p.Float(cs.KeyRecipePassThreshold)
	cfg.RecipeSampleCount = p.Int(cs.KeyRecipeSampleCount)
	cfg.InferenceMaxConcurrency = p.Int(cs.KeyInferenceMaxConcurrency)
	// The values just applied are what this process runs until it restarts.
	p.FreezeStartup()
}

// liveInt reads key on every use.
func liveInt(p *cs.Provider, key string) service.IntFn {
	return func() int { return p.Int(key) }
}
