package v1

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fakeFeedbackLookup struct {
	votes map[string]string
	err   error
}

func (f fakeFeedbackLookup) Get(_ context.Context, _ string, ids []string) (map[string]matching.Feedback, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]matching.Feedback{}
	for _, id := range ids {
		if v, ok := f.votes[id]; ok {
			out[id] = matching.Feedback{OpportunityID: id, Vote: v}
		}
	}
	return out, nil
}

func TestMarkedNotForMe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := &OpportunityFanOutConsumer{deps: OpportunityFanOutConsumerDeps{
		Feedback: fakeFeedbackLookup{votes: map[string]string{"o_no": matching.VoteNotForMe, "o_yes": matching.VoteGood}},
	}}
	require.True(t, c.markedNotForMe(ctx, "c1", "o_no"), "no alert for a listing marked not for me")
	require.False(t, c.markedNotForMe(ctx, "c1", "o_yes"))
	require.False(t, c.markedNotForMe(ctx, "c1", "o_new"))

	failing := &OpportunityFanOutConsumer{deps: OpportunityFanOutConsumerDeps{Feedback: fakeFeedbackLookup{err: errors.New("db down")}}}
	require.True(t, failing.markedNotForMe(ctx, "c1", "o_no"), "a failed lookup holds the alert back (fail closed)")
	require.False(t, (&OpportunityFanOutConsumer{}).markedNotForMe(ctx, "c1", "o_no"))
}
