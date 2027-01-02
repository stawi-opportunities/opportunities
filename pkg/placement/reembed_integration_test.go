//go:build integration

package placement_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/placement"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestReembedWorker_DrainsQueuedCandidates(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) }

	for _, c := range []string{"cand_ok", "cand_empty", "cand_fail"} {
		require.NoError(t, placement.EnqueueReembed(g, c, "test"))
	}
	require.NoError(t, placement.EnqueueReembed(g, "cand_ok", "test"), "queuing again is a no-op")

	var calls []string
	w := &placement.ReembedWorker{DB: db, Reembed: func(_ context.Context, id string) error {
		calls = append(calls, id)
		switch id {
		case "cand_empty":
			return placement.ErrNothingToEmbed
		case "cand_fail":
			return errors.New("embedder down")
		}
		return nil
	}}
	n, err := w.DrainDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.ElementsMatch(t, []string{"cand_ok", "cand_empty", "cand_fail"}, calls)

	status := map[string]string{}
	rows, err := sqlDB.QueryContext(ctx, `SELECT candidate_id, status FROM placement_reembed_outbox`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var c, s string
		require.NoError(t, rows.Scan(&c, &s))
		status[c] = s
	}
	require.NoError(t, rows.Err())
	require.Equal(t, map[string]string{"cand_ok": "sent", "cand_empty": "sent", "cand_fail": "pending"}, status)

	// The failed one waits for its backoff, so an immediate drain does nothing.
	calls = nil
	n, err = w.DrainDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, calls)

	// The Trustage sweep runs one bounded pass, drains new work and removes
	// settled rows past retention without touching rows waiting to retry.
	require.NoError(t, placement.EnqueueReembed(g, "cand_sweep", "test"))
	calls = nil
	sum, err := w.Sweep(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Drained)
	require.Equal(t, []string{"cand_sweep"}, calls)
	sum, err = w.Sweep(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, sum.Drained)

	_, err = sqlDB.ExecContext(ctx,
		`UPDATE placement_reembed_outbox SET modified_at = now() - interval '31 days' WHERE status = 'sent'`)
	require.NoError(t, err)
	sum, err = w.Sweep(ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 3, sum.RetentionDeleted)
	var left int
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		`SELECT count(*) FROM placement_reembed_outbox`).Scan(&left))
	require.Equal(t, 1, left, "the failed row waiting to retry is kept")
}
