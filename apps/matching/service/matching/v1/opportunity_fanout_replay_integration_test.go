//go:build integration

package v1

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestOpportunityFanOutConsumer_ReplayIsBudgetNeutralRefreshOnly(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)

	vec := make([]float32, 1024)
	vec[0] = 1
	idx := matching.NewIndexStore(db)
	for _, id := range []string{"cand_1", "cand_2"} {
		require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{
			CandidateID: id, Embedding: vec, MinScore: 0.1, DailyCap: 25, WeeklyCap: 100,
			Kinds: []string{"job"}, Enabled: true,
		}))
	}
	store := matching.NewStore(db)
	c := NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{
		KNN: matching.NewKNN(db), Store: store, EventLog: matching.NewEventLog(db),
		DailyCap: matching.NewPGDailyCapQuery(db),
	})
	notified := 0
	c.notify = func(context.Context, matching.FanOutResult, eventsv1.OpportunityFanOutV1) { notified++ }

	run := func(oppID string, replay bool) {
		payload, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, eventsv1.OpportunityFanOutV1{
			OpportunityID: oppID, Title: "Go engineer", Kind: "job", Embedding: vec, Replay: replay,
		}))
		require.NoError(t, err)
		require.NoError(t, c.Handle(ctx, nil, payload))
	}
	count := func() int {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_matches`).Scan(&n))
		return n
	}
	daily := func(cand string) int {
		n, err := matching.NewPGDailyCapQuery(db).TodayCount(ctx, cand)
		require.NoError(t, err)
		return n
	}
	week := func(cand string) int {
		n, err := store.CountNonOverflowThisWeek(ctx, cand)
		require.NoError(t, err)
		return n
	}

	// Live fan-out of opp_1 creates one match per candidate and notifies.
	run("opp_1", false)
	require.Equal(t, 2, count())
	require.Equal(t, 1, notified)
	d1, w1 := daily("cand_1"), week("cand_1")
	require.Equal(t, 1, d1)

	// Lower the stored score so the replay has something to raise.
	_, err := db.ExecContext(ctx, `UPDATE candidate_matches SET score = 0.01`)
	require.NoError(t, err)

	// Replay of an existing listing refreshes scores, adds nothing, spends no budget.
	run("opp_1", true)
	require.Equal(t, 2, count())
	require.Equal(t, 1, notified, "a replay must not alert")
	require.Equal(t, d1, daily("cand_1"), "a replay must not burn the daily cap")
	require.Equal(t, w1, week("cand_1"), "a replay must not use the weekly budget")
	var score float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT score FROM candidate_matches WHERE candidate_id='cand_1'`).Scan(&score))
	require.Greater(t, score, 0.01, "the replay raises the score under the current rules")

	// A replay of a listing with no stored matches inserts none.
	run("opp_2", true)
	require.Equal(t, 2, count(), "a replay never inserts new match rows")
	require.Equal(t, d1, daily("cand_1"))
	require.Equal(t, w1, week("cand_1"))
	require.Equal(t, 1, notified)

	// Terminal states are preserved.
	_, err = db.ExecContext(ctx, `UPDATE candidate_matches SET status='dismissed', score=0.01 WHERE candidate_id='cand_2'`)
	require.NoError(t, err)
	run("opp_1", true)
	var st string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status||score::text FROM candidate_matches WHERE candidate_id='cand_2'`).Scan(&st))
	require.Equal(t, "dismissed0.01", st)
}
