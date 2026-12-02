package howtoapply

import (
	"context"
	"database/sql"
	"fmt"
)

// CountGivenUp counts active rows the backfill gave up on (marked failed
// after its maximum attempts); they are out of the backlog.
func CountGivenUp(ctx context.Context, db *sql.DB) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM opportunities
		WHERE `+activePredicate+` AND attributes->>'how_to_apply_peel' = 'failed'`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("howtoapply: count given-up rows: %w", err)
	}
	return n, nil
}

// MaxRetryGivenUp bounds one RetryGivenUp call.
const MaxRetryGivenUp = 1000

// RetryGivenUp returns up to limit given-up rows to the backlog (the newest
// first) by clearing their failed marker and attempt count, so the backfill
// peels them again, e.g. after an inference outage or a model change. It
// returns how many rows it re-queued.
func RetryGivenUp(ctx context.Context, db *sql.DB, limit int) (int64, error) {
	if limit <= 0 || limit > MaxRetryGivenUp {
		limit = MaxRetryGivenUp
	}
	res, err := db.ExecContext(ctx, `UPDATE opportunities SET
	attributes = COALESCE(attributes,'{}'::jsonb) - 'how_to_apply_peel' - 'how_to_apply_peel_attempts' - 'how_to_apply_peel_failed_at'
	WHERE canonical_id IN (
		SELECT canonical_id FROM opportunities
		 WHERE `+activePredicate+` AND attributes->>'how_to_apply_peel' = 'failed'
		 ORDER BY first_seen_at DESC LIMIT $1)`, limit)
	if err != nil {
		return 0, fmt.Errorf("howtoapply: retry given-up rows: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
