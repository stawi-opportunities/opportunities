//go:build integration

package howtoapply_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
)

// Given-up rows are counted outside the backlog; a retry returns the newest
// of them to it with a fresh attempt count, and leaves the rest alone.
func TestRetryGivenUp(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	now := time.Now()
	failed := `{"how_to_apply_peel":"failed","how_to_apply_peel_attempts":5,"how_to_apply_peel_failed_at":"2026-11-01T00:00:00Z"}`
	seedRaw(t, db, "f-old", "Old", "excerpt", "", body, failed, now.Add(-48*time.Hour))
	seedRaw(t, db, "f-new", "New", "excerpt", "", body, failed, now.Add(-time.Hour))
	seed(t, db, "ok-1", "Done", body, "Email us", `{"how_to_apply_peel":"ok"}`, now)

	n, err := howtoapply.CountGivenUp(ctx, db)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	before, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)

	requeued, err := howtoapply.RetryGivenUp(ctx, db, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, requeued)
	var attrs string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT attributes::text FROM opportunities WHERE canonical_id='f-new'`).Scan(&attrs))
	require.NotContains(t, attrs, "how_to_apply_peel")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT attributes->>'how_to_apply_peel' FROM opportunities WHERE canonical_id='f-old'`).Scan(&attrs))
	require.Equal(t, "failed", attrs, "only the newest row within the limit is retried")

	after, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.Equal(t, before.Total()+1, after.Total(), "the retried row is back in the backlog")
}
