package service

import (
	"context"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/background"
)

// BackgroundLoops is the crawler's long-running loops: the internal-overdue
// sweep (INTERNAL_OVERDUE_INTERVAL > 0) and crawl-data retention
// (RETENTION_INTERVAL > 0). They are registered together with
// background.Option; registering each with frame.WithBackgroundConsumer kept
// only the last, so with both enabled the overdue sweep never ran.
func BackgroundLoops(
	overdueInterval time.Duration, overdue func(context.Context) error,
	retentionInterval time.Duration, retention func(context.Context) error,
) []background.Loop {
	var loops []background.Loop
	if overdueInterval > 0 {
		loops = append(loops, background.Loop{Name: "internal-overdue", Run: overdue})
	}
	if retentionInterval > 0 {
		loops = append(loops, background.Loop{Name: "crawl-retention", Run: retention})
	}
	return loops
}

// BootReconcileLoop returns the one-shot background loop that drives every
// source's Trustage crawl schedule to match its status at crawler boot.
// Register it through background.Option alongside the long-running loops:
// Frame runs it asynchronously, so a slow or unavailable Trustage never blocks
// startup. Failures are logged and the loop finishes cleanly; it never stops
// the service.
func BootReconcileLoop(lister SourceScheduleReconciler, client WorkflowClient, target ScheduleTarget) background.Loop {
	return background.Loop{
		Name: "source-schedule-boot-reconcile",
		Run: func(ctx context.Context) error {
			if client == nil || target.BaseURL == "" || ctx.Err() != nil {
				return nil
			}
			all, err := lister.ListAll(ctx)
			if err != nil {
				if ctx.Err() == nil {
					util.Log(ctx).WithError(err).Warn("source-schedules: boot reconcile ListAll failed")
				}
				return nil
			}
			ReconcileSourceSchedules(ctx, client, all, target)
			return nil
		},
	}
}
