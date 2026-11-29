package howtoapply

import (
	"context"
	"database/sql"
	"fmt"
)

// The backlog is the set of active rows waiting for a peel: held new
// listings (pending), edited rows (stale) and legacy rows never peeled (no
// marker and no how_to_apply). FetchBatch and BacklogIndexSQL share these
// clauses verbatim so the planner can use the partial index.
const (
	activePredicate  = `hidden=false AND status='active'`
	backlogPredicate = activePredicate + `
   AND COALESCE(attributes->>'how_to_apply_peel','') IN ('','pending','stale')
   AND (COALESCE(attributes->>'how_to_apply_peel','') IN ('pending','stale') OR how_to_apply IS NULL OR btrim(how_to_apply)='')`
	// backlogOrder peels edited rows first, then the newest listings.
	backlogOrder = `(COALESCE(attributes->>'how_to_apply_peel','') = 'stale') DESC, first_seen_at DESC`
)

// BacklogIndexName is the partial index serving FetchBatch.
const BacklogIndexName = "opportunities_peel_backlog_idx"

// BacklogIndexSQL builds the partial index without blocking writes. CREATE
// INDEX CONCURRENTLY cannot run inside a transaction, so it is not a
// migration file (Frame applies those in one); EnsureBacklogIndex runs it.
const BacklogIndexSQL = `CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + BacklogIndexName + `
  ON opportunities (` + backlogOrder + `)
  WHERE ` + backlogPredicate

// EnsureBacklogIndex creates the backlog index outside any transaction. A
// CONCURRENTLY build that died part-way leaves an invalid index that IF NOT
// EXISTS would keep, so that one is dropped and rebuilt. Run it from the
// setup Job, on a connection that is not inside a transaction.
func EnsureBacklogIndex(ctx context.Context, db *sql.DB) error {
	var invalid bool
	err := db.QueryRowContext(ctx, `SELECT NOT i.indisvalid FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relname = $1 AND pg_table_is_visible(c.oid)`, BacklogIndexName).Scan(&invalid)
	switch {
	case err == sql.ErrNoRows:
	case err != nil:
		return fmt.Errorf("howtoapply: inspect backlog index: %w", err)
	case invalid:
		if _, err := db.ExecContext(ctx, `DROP INDEX CONCURRENTLY IF EXISTS `+BacklogIndexName); err != nil {
			return fmt.Errorf("howtoapply: drop invalid backlog index: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, BacklogIndexSQL); err != nil {
		return fmt.Errorf("howtoapply: create backlog index: %w", err)
	}
	return nil
}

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
		count(*) FILTER (WHERE attributes->>'how_to_apply_peel' = 'pending'),
		count(*) FILTER (WHERE attributes->>'how_to_apply_peel' = 'stale'),
		count(*) FILTER (WHERE COALESCE(attributes->>'how_to_apply_peel','') = '')
		FROM opportunities WHERE `+backlogPredicate).Scan(&b.Pending, &b.Stale, &b.Legacy)
	if err != nil {
		return b, fmt.Errorf("howtoapply: count backlog: %w", err)
	}
	return b, nil
}
