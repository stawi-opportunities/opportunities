package service

import (
	"context"
	"time"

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
