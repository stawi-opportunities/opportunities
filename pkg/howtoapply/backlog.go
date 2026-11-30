package howtoapply

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// The backlog is the set of active rows waiting for a peel: every row with
// raw text waiting in description_raw (held new listings, edited rows marked
// stale, and rows an older backfill marked ok/none by peeling the
// placeholder), plus legacy rows never peeled (no marker, no how_to_apply),
// plus rows peeled (ok or none) by an older peel algorithm: their stored
// fingerprint (how_to_apply_peel_src) lacks the current
// jobqueue.PeelAlgoVersion prefix, so a leak the old algorithm let through
// is peeled again without any manual write.
// Rows the backfill gave up on (failed) are out. FetchBatch uses these
// clauses; the partial index opportunities_peel_backlog_v2_idx (declared on
// jobqueue.OpportunityRecord) repeats them so the planner can use it.
const (
	activePredicate  = `hidden=false AND status='active'`
	backlogPredicate = activePredicate + `
   AND COALESCE(attributes->>'how_to_apply_peel','') <> 'failed'
   AND (description_raw IS NOT NULL
        OR (COALESCE(attributes->>'how_to_apply_peel','') = '' AND (how_to_apply IS NULL OR btrim(how_to_apply)=''))
        OR (attributes->>'how_to_apply_peel' IN ('ok','none')
            AND COALESCE(attributes->>'how_to_apply_peel_src','') <> ''
            AND attributes->>'how_to_apply_peel_src' NOT LIKE '` + jobqueue.PeelAlgoVersion + `:%'))`
	// backlogOrder peels edited rows first, then the newest listings.
	backlogOrder = `(COALESCE(attributes->>'how_to_apply_peel','') = 'stale') DESC, first_seen_at DESC`
)

// BacklogIndexName is the partial index serving FetchBatch, declared on the
// jobqueue.OpportunityRecord model.
const BacklogIndexName = "opportunities_peel_backlog_v2_idx"

// Backlog counts the rows waiting for a peel.
type Backlog struct {
	Pending int64 `json:"pending"` // new listings held behind a placeholder
	Stale   int64 `json:"stale"`   // edited listings waiting for a re-peel
	Legacy  int64 `json:"legacy"`  // older rows published unpeeled
}

// Total is every row waiting for a peel.
func (b Backlog) Total() int64 { return b.Pending + b.Stale + b.Legacy }

// CountBacklog counts the backlog (served by the partial index).
func CountBacklog(ctx context.Context, db *sql.DB) (Backlog, error) {
	var b Backlog
	err := db.QueryRowContext(ctx, `SELECT
		count(*) FILTER (WHERE description_raw IS NOT NULL AND COALESCE(attributes->>'how_to_apply_peel','') <> 'stale'),
		count(*) FILTER (WHERE attributes->>'how_to_apply_peel' = 'stale'),
		count(*) FILTER (WHERE description_raw IS NULL)
		FROM opportunities WHERE `+backlogPredicate).Scan(&b.Pending, &b.Stale, &b.Legacy)
	if err != nil {
		return b, fmt.Errorf("howtoapply: count backlog: %w", err)
	}
	return b, nil
}
