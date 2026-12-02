package repository

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// SourceRunHealth is a source's latest crawl run and its 7-day yield, from
// the crawl database (crawl_runs).
type SourceRunHealth struct {
	SourceID        string     `json:"source_id"`
	LastRunID       string     `json:"last_run_id"`
	LastRunStatus   string     `json:"last_run_status"`
	LastRunAt       *time.Time `json:"last_run_at"`
	LastCompletedAt *time.Time `json:"last_completed_at"`
	// LastErrorCode is the latest run's error code, e.g.
	// authorization_pending or robots_disallowed.
	LastErrorCode    string `json:"last_error_code"`
	LastErrorMessage string `json:"last_error_message"`
	LastTruncated    string `json:"last_truncated"`
	LastFound        int64  `json:"last_found"`
	LastEmitted      int64  `json:"last_emitted"`
	LastRejected     int64  `json:"last_rejected"`
	Runs7d           int64  `json:"runs_7d"`
	Failed7d         int64  `json:"failed_7d"`
	Found7d          int64  `json:"found_7d"`
	Emitted7d        int64  `json:"emitted_7d"`
}

// SourceRunHealthByID returns the run health of the given sources (all sources
// with runs when ids is empty).
func SourceRunHealthByID(ctx context.Context, db func(context.Context, bool) *gorm.DB, ids []string) (map[string]SourceRunHealth, error) {
	q := `WITH last AS (
  SELECT DISTINCT ON (source_id) source_id, id, status, started_at, completed_at,
         COALESCE(error_code,'') AS error_code, COALESCE(error_message,'') AS error_message,
         COALESCE(truncated,'') AS truncated, jobs_found, jobs_emitted, jobs_rejected
    FROM crawl_runs WHERE deleted_at IS NULL %s
   ORDER BY source_id, scheduled_at DESC
), week AS (
  SELECT source_id, count(*) AS runs, count(*) FILTER (WHERE status = 'failed') AS failed,
         COALESCE(sum(jobs_found),0) AS found, COALESCE(sum(jobs_emitted),0) AS emitted
    FROM crawl_runs WHERE deleted_at IS NULL AND scheduled_at > now() - interval '7 days' %s
   GROUP BY source_id
)
SELECT last.source_id, last.id AS last_run_id, last.status AS last_run_status, last.started_at AS last_run_at,
       last.completed_at AS last_completed_at, last.error_code AS last_error_code,
       last.error_message AS last_error_message, last.truncated AS last_truncated,
       last.jobs_found AS last_found, last.jobs_emitted AS last_emitted, last.jobs_rejected AS last_rejected,
       COALESCE(week.runs,0) AS runs7d, COALESCE(week.failed,0) AS failed7d,
       COALESCE(week.found,0) AS found7d, COALESCE(week.emitted,0) AS emitted7d
  FROM last LEFT JOIN week USING (source_id)`
	filter, args := "", []any{}
	if len(ids) > 0 {
		filter = "AND source_id IN ?"
		args = []any{ids, ids}
	}
	var rows []SourceRunHealth
	if err := db(ctx, true).WithContext(ctx).Raw(fmt.Sprintf(q, filter, filter), args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("source run health: %w", err)
	}
	out := make(map[string]SourceRunHealth, len(rows))
	for _, r := range rows {
		out[r.SourceID] = r
	}
	return out, nil
}

// SourceListingCounts returns each source's active listing count from the
// product database (opportunity_sources).
func SourceListingCounts(ctx context.Context, productDB func(context.Context, bool) *gorm.DB, ids []string) (map[string]int64, error) {
	q := `SELECT source_id, count(*) FILTER (WHERE active) AS active FROM opportunity_sources`
	args := []any{}
	if len(ids) > 0 {
		q += ` WHERE source_id IN ?`
		args = append(args, ids)
	}
	q += ` GROUP BY source_id`
	var rows []struct {
		SourceID string
		Active   int64
	}
	if err := productDB(ctx, true).WithContext(ctx).Raw(q, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("source listing counts: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.SourceID] = r.Active
	}
	return out, nil
}
