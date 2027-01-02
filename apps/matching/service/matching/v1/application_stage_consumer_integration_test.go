//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/matching/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestApplicationStageConsumer_RecordsMilestonesOnceAndVisibly(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewStore(db)
	outcomes := applications.NewOutcomeStore(db)
	pub := &fakePublisher{}
	dlq := v1.NewDLQGuard(pub, eventsv1.SubjectMatchingDeadletter, 5)
	c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{
		Store: store, Outcomes: outcomes, DLQ: dlq,
	})

	t0 := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	event1 := eventsv1.ApplicationStageChangedV1{
		EventID: "evt-1", TenantID: "tenant-1", PartitionID: "partition-1",
		ApplicationID: "ats-app-1", ProfileID: "seeker-stream-1", JobID: "job-1",
		FromStage: "applied", ToStage: "screen", Revision: 1, OccurredAt: t0,
	}

	require.NoError(t, c.Handle(ctx, nil, stageEnvelope(t, event1)))

	events, err := outcomes.ListEventsByCandidate(ctx, "seeker-stream-1", 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, "ats_reported", events[0].Verification)
	require.Equal(t, string(applications.OutcomeInReview), events[0].Outcome)
	require.Equal(t, eventsv1.ApplicationStageDedupeKey("ats-app-1", 1), events[0].DedupeKey)
	require.Equal(t, string(applications.SourceStawiHire), events[0].Source)
	appID := events[0].ApplicationID
	require.NotEmpty(t, appID)

	state, err := outcomes.GetState(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInReview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationATSReported, state.Verification)

	tracker, err := store.GetByID(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, string(applications.SourceStawiHire), tracker.Source)
	require.Equal(t, "ats-app-1", tracker.SourceRef)
	require.Equal(t, applications.StatusScreening, tracker.Status)

	// Duplicate replay of the same outbox event writes nothing new.
	require.NoError(t, c.Handle(ctx, nil, stageEnvelope(t, event1)))
	require.NoError(t, c.Handle(ctx, map[string]string{"Nats-Redelivery-Count": "2"}, stageEnvelope(t, event1)))
	n, err := outcomes.CountEvents(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, 1, n, "replaying the same event writes one milestone")

	// A later revision records the next milestone with its own key.
	event2 := event1
	event2.EventID, event2.FromStage, event2.ToStage, event2.Revision = "evt-2", "screen", "interview", 2
	event2.OccurredAt = t0.Add(time.Hour)
	event2Raw := stageEnvelope(t, event2)
	require.NoError(t, c.Handle(ctx, nil, event2Raw))
	require.NoError(t, c.Handle(ctx, nil, event2Raw))
	n, err = outcomes.CountEvents(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	state, err = outcomes.GetState(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationATSReported, state.Verification)

	// Replaying the older event is idempotent and must not regress the state.
	require.NoError(t, c.Handle(ctx, nil, stageEnvelope(t, event1)))
	n, err = outcomes.CountEvents(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	state, err = outcomes.GetState(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)

	// Extra employer-private fields in a payload never reach the ledger.
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectApplicationStageChanged, map[string]any{
		"event_id": "evt-3", "tenant_id": "tenant-1", "partition_id": "partition-1",
		"application_id": "ats-app-1", "profile_id": "seeker-stream-1", "job_id": "job-1",
		"from_stage": "interview", "to_stage": "offer", "revision": 3,
		"occurred_at": t0.Add(2 * time.Hour),
		"note":        "employer private note", "score": 99.0, "summary": "private summary",
	}))
	require.NoError(t, err)
	require.NoError(t, c.Handle(ctx, nil, raw))
	n, err = outcomes.CountEvents(ctx, appID)
	require.NoError(t, err)
	require.Equal(t, 3, n)
	events, err = outcomes.ListEventsByCandidate(ctx, "seeker-stream-1", 10)
	require.NoError(t, err)
	for _, e := range events {
		for _, secret := range []string{"employer private note", "private summary", "99"} {
			require.False(t, strings.Contains(string(e.Data), secret), "ledger leaked %q", secret)
		}
	}
	require.Empty(t, pub.published, "healthy messages must not dead-letter")
}
