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

func TestOpportunityFanOutConsumer_ReplayWritesMatchesWithoutNotifying(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)

	vec := make([]float32, 1024)
	vec[0] = 1
	require.NoError(t, matching.NewIndexStore(db).Upsert(ctx, matching.CandidateIndex{
		CandidateID: "cand_1", Embedding: vec, MinScore: 0.1, DailyCap: 25, WeeklyCap: 100,
		Kinds: []string{"job"}, Enabled: true,
	}))

	c := NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{
		KNN: matching.NewKNN(db), Store: matching.NewStore(db), EventLog: matching.NewEventLog(db),
	})
	notified := 0
	c.notify = func(context.Context, matching.FanOutResult, eventsv1.OpportunityFanOutV1) { notified++ }

	run := func(replay bool) {
		payload, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, eventsv1.OpportunityFanOutV1{
			OpportunityID: "opp_1", Title: "Go engineer", Kind: "job", Embedding: vec, Replay: replay,
		}))
		require.NoError(t, err)
		require.NoError(t, c.Handle(ctx, nil, payload))
	}
	count := func() int {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_matches`).Scan(&n))
		return n
	}

	run(true)
	require.Equal(t, 1, count(), "a replay still writes the match under the current rules")
	require.Zero(t, notified, "a replay must not alert the candidate")

	run(true)
	require.Equal(t, 1, count(), "replaying twice upserts, never duplicates")
	require.Zero(t, notified)

	run(false)
	require.Equal(t, 1, count())
	require.Equal(t, 1, notified, "the live (non-replay) path still notifies")
}
