package service

import (
	"context"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"
)

// RunInternalOverdueLoop periodically dispatches overdue sources without
// depending on Trustage HTTP callbacks. Trustage remains the preferred
// driver for healthy per-source schedules; this loop is the resilience
// path when schedules never activate or Trustage cannot call the admin API.
//
// Intended as a Frame WithBackgroundConsumer: Frame owns the goroutine and
// service shutdown cancels ctx. Returns nil on clean stop; non-nil would
// tear down the whole service (we never return transient sweep errors).
//
// interval <= 0 disables the loop (immediate return). The first tick runs
// after a short boot delay so migration/seed/reconcile finish first.
func RunInternalOverdueLoop(
	ctx context.Context,
	svc *frame.Service,
	lister CrawlOverdueLister,
	bumper NextCrawlBumper,
	admit Admitter,
	batch IntFn,
	interval time.Duration,
) error {
	if interval <= 0 {
		util.Log(ctx).Info("internal-overdue: disabled")
		return nil
	}
	batchSize := func() int {
		if n := batch.resolve(25); n > 0 {
			return n
		}
		return 25
	}
	log := util.Log(ctx)
	log.WithField("interval", interval.String()).WithField("batch", batchSize()).
		Info("internal-overdue: loop started")

	// Fire once after boot (2m) so newly seeded sources (next_crawl_at≈now)
	// are dispatched without waiting OverdueSlack or a full interval.
	boot := time.NewTimer(2 * time.Minute)
	ticker := time.NewTicker(interval)
	defer boot.Stop()
	defer ticker.Stop()

	runOnce := func(slack time.Duration) {
		tctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		res, err := DispatchOverdue(tctx, svc, lister, bumper, admit, batchSize(), slack)
		if err != nil {
			log.WithError(err).Warn("internal-overdue: sweep failed")
			return
		}
		log.WithField("dispatched", res.Dispatched).WithField("due", res.Due).
			WithField("throttled", res.Throttled).WithField("slack", slack.String()).
			Info("internal-overdue: sweep complete")
	}

	for {
		select {
		case <-ctx.Done():
			log.Info("internal-overdue: stopped")
			return nil
		case <-boot.C:
			// Zero slack on first boot tick so seeds with next_crawl_at=now are eligible.
			runOnce(0)
		case <-ticker.C:
			// Steady-state: same slack as the Trustage overdue cron.
			runOnce(OverdueSlack)
		}
	}
}
