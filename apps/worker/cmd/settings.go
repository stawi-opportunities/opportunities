package main

import (
	"context"

	"github.com/pitabwire/util"

	workercfg "github.com/stawi-opportunities/opportunities/apps/worker/config"
	cs "github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// loadSettings reads the admin overrides once at start-up. A failure (the
// table not migrated yet, the database briefly down) is logged and the
// process starts on env and defaults; the provider loop retries.
func loadSettings(ctx context.Context, p *cs.Provider) {
	if err := p.EnvError(); err != nil {
		util.Log(ctx).WithError(err).Fatal("worker: invalid crawl setting in env")
	}
	if err := p.Refresh(ctx); err != nil {
		util.Log(ctx).WithError(err).Warn("worker: crawl settings not loaded; using env and defaults until the next refresh")
	}
}

// applyRestartSettings overlays the start-up-only settings on cfg (they size
// the ingest pool and the embedder's semaphore).
func applyRestartSettings(cfg *workercfg.Config, p *cs.Provider) {
	cfg.PostgresBatchSize = p.Int(cs.KeyWorkerBatchSize)
	cfg.PostgresConcurrency = p.Int(cs.KeyWorkerConcurrency)
	cfg.PostgresMaxAttempts = p.Int(cs.KeyWorkerMaxAttempts)
	cfg.EmbeddingMaxConcurrency = p.Int(cs.KeyEmbeddingConcurrency)
}

// unpeeledModeFunc reads the unpeeled-listing policy on every ingest.
func unpeeledModeFunc(p *cs.Provider) func() jobqueue.UnpeeledMode {
	return func() jobqueue.UnpeeledMode {
		m, err := jobqueue.ParseUnpeeledMode(p.String(cs.KeyHowToApplyUnpeeledMode))
		if err != nil {
			return jobqueue.UnpeeledHold
		}
		return m
	}
}

// reconcilePolicyFunc reads the reconcile policy for every command.
func reconcilePolicyFunc(p *cs.Provider) func() jobqueue.ReconcilePolicy {
	return func() jobqueue.ReconcilePolicy {
		mode, err := jobqueue.ParseReconcileMode(p.String(cs.KeyReconcileMode))
		if err != nil {
			mode = jobqueue.ReconcileEnforce
		}
		return jobqueue.ReconcilePolicy{
			Mode:         mode,
			Grace:        p.Duration(cs.KeyReconcileGrace),
			MaxFraction:  p.Float(cs.KeyReconcileMaxFraction),
			MaxRows:      p.Int(cs.KeyReconcileMaxRows),
			MinRows:      p.Int(cs.KeyReconcileMinRows),
			MissedPasses: p.Int(cs.KeyReconcileMissedPasses),
		}
	}
}

// expiryPolicyFunc reads the retention expiry policy before every sweep.
func expiryPolicyFunc(p *cs.Provider) func() jobqueue.ExpiryPolicy {
	return func() jobqueue.ExpiryPolicy {
		mode, err := jobqueue.ParseReconcileMode(p.String(cs.KeyExpiryMode))
		if err != nil {
			mode = jobqueue.ReconcileEnforce
		}
		return jobqueue.ExpiryPolicy{
			Mode:        mode,
			MinAge:      p.Duration(cs.KeyExpiryMinAge),
			MissedRuns:  p.Int(cs.KeyExpiryMissedRuns),
			MaxAge:      p.Duration(cs.KeyExpiryMaxAge),
			MaxFraction: p.Float(cs.KeyExpiryMaxFraction),
			MaxRows:     p.Int(cs.KeyExpiryMaxRows),
			MinRows:     p.Int(cs.KeyExpiryMinRows),
			MaxTotal:    p.Int(cs.KeyExpiryMaxTotal),
		}
	}
}
