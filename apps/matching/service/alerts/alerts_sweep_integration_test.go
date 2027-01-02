//go:build integration

package alerts_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Trustage fires the alert outbox sweep every minute and overlapping runs
// must deliver each due row once. The sweep also expires closed pending
// recommendations and removes settled rows past retention.
func TestDispatcher_SweepDeliversOnceAndCleansUp(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	limits := freetier.Default()
	capture, d := newDispatcher(t, db, limits)

	free := seed(t, ctx, db, "sweep-1", "free", false, 3)
	require.NoError(t, d.Send(ctx, alerts.Alert{
		CandidateID: "sweep-1", BatchID: "sweep-b1", Matches: free.Matches[:1],
	}))
	dueNow(t, ctx, db)

	// A pending recommendation for a listing that is no longer live is
	// expired by the same pass.
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('sweep-exp', 'sweep-exp')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
		VALUES ('sweep-exp-opp', 'sweep-exp-opp', 'job', 'Closed', 'https://x.test/closed', 'active', true)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_recommendations
		(id, candidate_id, opportunity_id, match_id, batch_id, status, offered_at)
		VALUES ('sweep-rec', 'sweep-exp', 'sweep-exp-opp', 'm-exp', 'b', 'pending', now())`)
	require.NoError(t, err)

	type outcome struct {
		sum alerts.SweepSummary
		err error
	}
	var wg sync.WaitGroup
	out := make(chan outcome, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sum, sweepErr := d.Sweep(ctx, 10)
			out <- outcome{sum: sum, err: sweepErr}
		}()
	}
	wg.Wait()
	close(out)

	var sent int
	var expired int64
	for o := range out {
		require.NoError(t, o.err)
		sent += o.sum.Sent
		expired += o.sum.ExpiredRecommendations
	}
	require.Equal(t, 1, sent, "overlapping sweeps deliver the due alert once")
	require.GreaterOrEqual(t, expired, int64(1))
	require.Len(t, capture.take(), 1)
	var recStatus string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status FROM candidate_recommendations WHERE id = 'sweep-rec'`).Scan(&recStatus))
	require.Equal(t, "expired", recStatus)

	// A second pass has nothing left to send.
	sum, err := d.Sweep(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, sum.Sent)
	require.Empty(t, capture.take())

	// Settled rows older than retention are deleted; newer ones stay.
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET modified_at = now() - interval '31 days' WHERE status = 'sent'`)
	require.NoError(t, err)
	sum, err = d.Sweep(ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, sum.RetentionDeleted)
	var remaining int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox`).Scan(&remaining))
	require.Zero(t, remaining)
}
