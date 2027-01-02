package tests

import (
	"context"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
)

// runOutboxLoop drives an OutboxWorker's bounded RunOnce pass on a test
// interval. Production uses the Trustage-scheduled admin endpoint; tests
// keep a loop so existing delivery/retry assertions exercise repeated passes.
func runOutboxLoop(ctx context.Context, worker *business.OutboxWorker, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := worker.RunOnce(ctx); err != nil && ctx.Err() == nil {
			util.Log(ctx).WithError(err).Warn("ats tests: outbox drain failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
