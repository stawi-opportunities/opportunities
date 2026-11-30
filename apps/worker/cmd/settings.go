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
// process starts on env and defaults with reconcile and expiry in dry_run
// (safeMode); the provider loop retries every refresh interval.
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
	// The values just applied are what this process runs until it restarts.
	p.FreezeStartup()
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

// safeMode is the mode a policy runs in: until the settings store has been
// read once (database briefly unreachable at boot) the worker only measures
// (dry_run) instead of hiding listings on a guessed policy.
func safeMode(p *cs.Provider, configured jobqueue.ReconcileMode) jobqueue.ReconcileMode {
	if !p.Loaded() && configured == jobqueue.ReconcileEnforce {
		return jobqueue.ReconcileDryRun
	}
	return configured
}

// reconcilePolicyFunc reads the reconcile policy for every command, from one
// snapshot of the settings.
func reconcilePolicyFunc(p *cs.Provider) func() jobqueue.ReconcilePolicy {
	return func() jobqueue.ReconcilePolicy {
		v := p.Snapshot()
		mode, err := jobqueue.ParseReconcileMode(v.String(cs.KeyReconcileMode))
		if err != nil {
			mode = jobqueue.ReconcileEnforce
		}
		return jobqueue.ReconcilePolicy{
			Mode:         safeMode(p, mode),
			Grace:        v.Duration(cs.KeyReconcileGrace),
			MaxFraction:  v.Float(cs.KeyReconcileMaxFraction),
			MaxRows:      v.Int(cs.KeyReconcileMaxRows),
			MinRows:      v.Int(cs.KeyReconcileMinRows),
			MissedPasses: v.Int(cs.KeyReconcileMissedPasses),
		}
	}
}

// expiryPolicyFunc reads the retention expiry policy before every sweep,
// from one snapshot of the settings.
func expiryPolicyFunc(p *cs.Provider) func() jobqueue.ExpiryPolicy {
	return func() jobqueue.ExpiryPolicy {
		v := p.Snapshot()
		mode, err := jobqueue.ParseReconcileMode(v.String(cs.KeyExpiryMode))
		if err != nil {
			mode = jobqueue.ReconcileEnforce
		}
		return jobqueue.ExpiryPolicy{
			Mode:        safeMode(p, mode),
			MinAge:      v.Duration(cs.KeyExpiryMinAge),
			MissedRuns:  v.Int(cs.KeyExpiryMissedRuns),
			MaxAge:      v.Duration(cs.KeyExpiryMaxAge),
			ClosedGrace: v.Duration(cs.KeyExpiryClosedGrace),
			MaxFraction: v.Float(cs.KeyExpiryMaxFraction),
			MaxRows:     v.Int(cs.KeyExpiryMaxRows),
			MinRows:     v.Int(cs.KeyExpiryMinRows),
			MaxTotal:    v.Int(cs.KeyExpiryMaxTotal),
		}
	}
}
