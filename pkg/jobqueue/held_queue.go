package jobqueue

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Held queues, as the held-listing gauges label them.
const (
	// HeldQueuePosts is free posts waiting for a moderator (the admin
	// "Posts to review" queue).
	HeldQueuePosts = "posts"
	// HeldQueueCrawled is crawled listings held as suspected scams.
	HeldQueueCrawled = "crawled"
)

// HeldQueueIndex serves HeldQueueStats: a partial index on the held
// listings only, built CONCURRENTLY by the matching setup Job.
const HeldQueueIndex = "opportunities_held_idx"

// HeldQueueIndexDDL builds HeldQueueIndex.
const HeldQueueIndexDDL = `CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + HeldQueueIndex +
	` ON opportunities (source_id, created_at) WHERE hidden AND hidden_reason LIKE 'held:%'`

// HeldQueueStat is one held queue: how many listings wait in it and when
// the oldest was created (its age approximates how long it has waited: a
// post is held when it is created).
type HeldQueueStat struct {
	Queue  string
	Count  int64
	Oldest time.Time
}

// HeldQueueStats reads every non-empty held queue (an empty one is absent).
// The predicate matches HeldQueueIndex, so it reads the index only.
func HeldQueueStats(ctx context.Context, db *gorm.DB) ([]HeldQueueStat, error) {
	var rows []struct {
		Post   bool
		Count  int64
		Oldest time.Time
	}
	if err := db.WithContext(ctx).Raw(`SELECT source_id IS NOT DISTINCT FROM ? AS post, count(*) AS count, min(created_at) AS oldest
		FROM opportunities WHERE hidden AND hidden_reason LIKE 'held:%'
		GROUP BY 1`, EmployerSourceID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("held queue stats: %w", err)
	}
	out := make([]HeldQueueStat, 0, len(rows))
	for _, r := range rows {
		q := HeldQueueCrawled
		if r.Post {
			q = HeldQueuePosts
		}
		out = append(out, HeldQueueStat{Queue: q, Count: r.Count, Oldest: r.Oldest.UTC()})
	}
	return out, nil
}
