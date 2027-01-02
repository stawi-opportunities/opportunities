package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/matching/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

type fakeStageSyncer struct {
	calls       int
	candidateID string
	got         applications.HireApplicationSync
	app         *applications.Application
	err         error
}

func (f *fakeStageSyncer) SyncHireApplication(_ context.Context, candidateID string, h applications.HireApplicationSync) (*applications.Application, bool, error) {
	f.calls++
	f.candidateID, f.got = candidateID, h
	if f.err != nil {
		return nil, false, f.err
	}
	if f.app != nil {
		return f.app, true, nil
	}
	return &applications.Application{
		ApplicationID: "tracker-app-1", CandidateID: candidateID,
		Source: string(applications.SourceStawiHire), SourceRef: h.ApplicationID,
		Status: applications.StatusScreening, CurrentStage: h.Stage,
		Channel: "online", JobSource: "Stawi Hire",
	}, true, nil
}

type fakeOutcomeRecorder struct {
	calls  int
	inputs []applications.OutcomeEventInput
	seen   map[string]bool
	err    error
}

func (f *fakeOutcomeRecorder) Record(_ context.Context, in applications.OutcomeEventInput) (applications.OutcomeRecordResult, error) {
	f.calls++
	if f.err != nil {
		return applications.OutcomeRecordResult{}, f.err
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if f.seen[in.DedupeKey] {
		return applications.OutcomeRecordResult{Recorded: false}, nil
	}
	f.seen[in.DedupeKey] = true
	f.inputs = append(f.inputs, in)
	return applications.OutcomeRecordResult{Recorded: true}, nil
}

func stageEventFixture() eventsv1.ApplicationStageChangedV1 {
	return eventsv1.ApplicationStageChangedV1{
		EventID: "evt-1", TenantID: "t1", PartitionID: "p1",
		ApplicationID: "ats-app-1", ProfileID: "seeker-1", JobID: "job-1",
		FromStage: "applied", ToStage: "screen", Revision: 1,
		OccurredAt: time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC),
	}
}

func stageEnvelope(t *testing.T, ev eventsv1.ApplicationStageChangedV1) []byte {
	t.Helper()
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectApplicationStageChanged, ev))
	require.NoError(t, err)
	return raw
}

func TestApplicationStageConsumer_NameIsSubject(t *testing.T) {
	c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{})
	require.Equal(t, "svc.opportunities.ats.application.stage_changed.v1", c.Name())
	require.Equal(t, eventsv1.SubjectApplicationStageChanged, c.Name())
}

func TestApplicationStageConsumer_RecordsAtsReportedOutcome(t *testing.T) {
	store := &fakeStageSyncer{}
	submitted := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	store.app = &applications.Application{
		ApplicationID: "tracker-app-1", CandidateID: "seeker-1",
		Source: string(applications.SourceStawiHire), SourceRef: "ats-app-1",
		Channel: "online", JobSource: "Stawi Hire", SubmittedAt: &submitted,
	}
	outcomes := &fakeOutcomeRecorder{}
	c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{Store: store, Outcomes: outcomes})
	ev := stageEventFixture()

	require.NoError(t, c.Handle(context.Background(), nil, stageEnvelope(t, ev)))

	require.Equal(t, 1, store.calls)
	require.Equal(t, ev.ProfileID, store.candidateID)
	require.Equal(t, ev.ApplicationID, store.got.ApplicationID)
	require.Equal(t, ev.JobID, store.got.JobID)
	require.Equal(t, ev.ToStage, store.got.Stage)
	require.Equal(t, ev.OccurredAt, store.got.UpdatedAt)

	require.Len(t, outcomes.inputs, 1)
	in := outcomes.inputs[0]
	require.Equal(t, "seeker-1", in.CandidateID)
	require.Equal(t, "tracker-app-1", in.ApplicationID)
	require.Equal(t, applications.OutcomeEventEmployer, in.EventType)
	require.Equal(t, applications.OutcomeInReview, in.Outcome)
	require.Equal(t, applications.VerificationATSReported, in.Verification)
	require.Equal(t, applications.SourceStawiHire, in.Source)
	require.Equal(t, applications.ActorSystem, in.Actor)
	require.Equal(t, ev.OccurredAt, in.OccurredAt)
	require.Equal(t, &submitted, in.AppliedAt)
	require.Equal(t, eventsv1.ApplicationStageDedupeKey(ev.ApplicationID, ev.Revision), in.DedupeKey)
	require.Equal(t, "ats_stage:ats-app-1:1", in.DedupeKey)
	require.Equal(t, "stawi_hire", in.Provider)
	require.Equal(t, "t1:p1", in.ConnectionID)
	require.Equal(t, ev.EventID, in.ExternalEventID)
	require.Equal(t, ev.Revision, in.Revision)
	require.Equal(t, map[string]any{
		"source": "stawi_hire_platform", "from_stage": "applied", "to_stage": "screen", "revision": int64(1),
	}, in.Data)
}

func TestApplicationStageConsumer_MapsAllStages(t *testing.T) {
	cases := []struct {
		stage string
		want  applications.Outcome
	}{
		{"applied", applications.OutcomeApplied},
		{"screen", applications.OutcomeInReview},
		{"interview", applications.OutcomeInterview},
		{"offer", applications.OutcomeOffer},
		{"hired", applications.OutcomeHired},
		{"rejected", applications.OutcomeNotSelected},
		{"withdrawn", applications.OutcomeWithdrawn},
	}
	for _, tc := range cases {
		t.Run(tc.stage, func(t *testing.T) {
			outcomes := &fakeOutcomeRecorder{}
			c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{
				Store: &fakeStageSyncer{}, Outcomes: outcomes,
			})
			ev := stageEventFixture()
			ev.ToStage = tc.stage
			require.NoError(t, c.Handle(context.Background(), nil, stageEnvelope(t, ev)))
			require.Len(t, outcomes.inputs, 1)
			require.Equal(t, tc.want, outcomes.inputs[0].Outcome)
			require.Equal(t, applications.VerificationATSReported, outcomes.inputs[0].Verification)
		})
	}
}

func TestApplicationStageConsumer_DuplicateReplayRecordsOnce(t *testing.T) {
	store := &fakeStageSyncer{}
	outcomes := &fakeOutcomeRecorder{}
	c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{Store: store, Outcomes: outcomes})
	payload := stageEnvelope(t, stageEventFixture())

	require.NoError(t, c.Handle(context.Background(), nil, payload))
	require.NoError(t, c.Handle(context.Background(), nil, payload))
	require.NoError(t, c.Handle(context.Background(), nil, payload))

	require.Equal(t, 1, len(outcomes.inputs), "replaying one event must write one milestone")
	require.Equal(t, 3, outcomes.calls, "every delivery is evaluated against the ledger")
	require.Equal(t, 3, store.calls, "tracker sync stays idempotent on replay")
}

func TestApplicationStageConsumer_IgnoresEmployerPrivateFields(t *testing.T) {
	store := &fakeStageSyncer{}
	outcomes := &fakeOutcomeRecorder{}
	c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{Store: store, Outcomes: outcomes})
	ev := stageEventFixture()
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectApplicationStageChanged, map[string]any{
		"event_id": ev.EventID, "tenant_id": ev.TenantID, "partition_id": ev.PartitionID,
		"application_id": ev.ApplicationID, "profile_id": ev.ProfileID, "job_id": ev.JobID,
		"from_stage": ev.FromStage, "to_stage": ev.ToStage, "revision": ev.Revision,
		"occurred_at": ev.OccurredAt,
		"note":        "employer private note", "score": 91.5, "summary": "private summary",
		"cover_note": "private cover note", "candidate_id": "internal-candidate",
	}))
	require.NoError(t, err)

	require.NoError(t, c.Handle(context.Background(), nil, raw))

	require.Len(t, outcomes.inputs, 1)
	encoded, err := json.Marshal(outcomes.inputs[0])
	require.NoError(t, err)
	for _, secret := range []string{"employer private note", "private summary", "private cover note", "internal-candidate", "91.5"} {
		require.False(t, strings.Contains(string(encoded), secret), "outcome leaked %q", secret)
	}
	for key := range outcomes.inputs[0].Data {
		require.Contains(t, []string{"source", "from_stage", "to_stage", "revision"}, key)
	}
}

func TestApplicationStageConsumer_ValidationAndErrors(t *testing.T) {
	valid := stageEnvelope(t, stageEventFixture())
	cases := []struct {
		name    string
		payload []byte
	}{
		{"empty payload", nil},
		{"malformed json", []byte("{")},
		{"missing event id", stageEnvelope(t, withStage(stageEventFixture(), func(e *eventsv1.ApplicationStageChangedV1) { e.EventID = "" }))},
		{"missing application id", stageEnvelope(t, withStage(stageEventFixture(), func(e *eventsv1.ApplicationStageChangedV1) { e.ApplicationID = "" }))},
		{"missing profile id", stageEnvelope(t, withStage(stageEventFixture(), func(e *eventsv1.ApplicationStageChangedV1) { e.ProfileID = "" }))},
		{"missing job id", stageEnvelope(t, withStage(stageEventFixture(), func(e *eventsv1.ApplicationStageChangedV1) { e.JobID = "" }))},
		{"zero revision", stageEnvelope(t, withStage(stageEventFixture(), func(e *eventsv1.ApplicationStageChangedV1) { e.Revision = 0 }))},
		{"unknown stage", stageEnvelope(t, withStage(stageEventFixture(), func(e *eventsv1.ApplicationStageChangedV1) { e.ToStage = "ghosted" }))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStageSyncer{}
			outcomes := &fakeOutcomeRecorder{}
			c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{Store: store, Outcomes: outcomes})
			require.Error(t, c.Handle(context.Background(), nil, tc.payload))
			require.Zero(t, store.calls)
			require.Zero(t, outcomes.calls)
		})
	}

	t.Run("valid payload decodes", func(t *testing.T) {
		store := &fakeStageSyncer{}
		outcomes := &fakeOutcomeRecorder{}
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{Store: store, Outcomes: outcomes})
		require.NoError(t, c.Handle(context.Background(), nil, valid))
	})
	t.Run("tracker error propagates without outcome", func(t *testing.T) {
		store := &fakeStageSyncer{err: errors.New("db down")}
		outcomes := &fakeOutcomeRecorder{}
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{Store: store, Outcomes: outcomes})
		require.Error(t, c.Handle(context.Background(), nil, valid))
		require.Zero(t, outcomes.calls)
	})
	t.Run("outcome error propagates", func(t *testing.T) {
		store := &fakeStageSyncer{}
		outcomes := &fakeOutcomeRecorder{err: errors.New("ledger down")}
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{Store: store, Outcomes: outcomes})
		require.Error(t, c.Handle(context.Background(), nil, valid))
	})
	t.Run("missing dependencies fail", func(t *testing.T) {
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{})
		require.Error(t, c.Handle(context.Background(), nil, valid))
	})
}

func withStage(ev eventsv1.ApplicationStageChangedV1, mutate func(*eventsv1.ApplicationStageChangedV1)) eventsv1.ApplicationStageChangedV1 {
	mutate(&ev)
	return ev
}

func TestApplicationStageConsumer_RetriesThenDeadLetters(t *testing.T) {
	valid := stageEnvelope(t, stageEventFixture())
	t.Run("below threshold returns error and does not dead-letter", func(t *testing.T) {
		pub := &fakePublisher{}
		guard := v1.NewDLQGuard(pub, eventsv1.SubjectMatchingDeadletter, 5)
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{
			Store: &fakeStageSyncer{err: errors.New("db down")}, Outcomes: &fakeOutcomeRecorder{}, DLQ: guard,
		})
		err := c.Handle(context.Background(), map[string]string{"Nats-Redelivery-Count": "3"}, valid)
		require.Error(t, err)
		require.Empty(t, pub.published)
	})
	t.Run("at threshold dead-letters and acknowledges", func(t *testing.T) {
		pub := &fakePublisher{}
		guard := v1.NewDLQGuard(pub, eventsv1.SubjectMatchingDeadletter, 5)
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{
			Store: &fakeStageSyncer{err: errors.New("db down")}, Outcomes: &fakeOutcomeRecorder{}, DLQ: guard,
		})
		err := c.Handle(context.Background(), map[string]string{"Nats-Redelivery-Count": "5"}, valid)
		require.NoError(t, err)
		require.Equal(t, [][]byte{valid}, pub.published)
		require.Equal(t, eventsv1.SubjectMatchingDeadletter, pub.subject)
	})
	t.Run("poison payload dead-letters at threshold", func(t *testing.T) {
		pub := &fakePublisher{}
		guard := v1.NewDLQGuard(pub, eventsv1.SubjectMatchingDeadletter, 5)
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{
			Store: &fakeStageSyncer{}, Outcomes: &fakeOutcomeRecorder{}, DLQ: guard,
		})
		poison := []byte("{not-json")
		err := c.Handle(context.Background(), map[string]string{"redelivery": "5"}, poison)
		require.NoError(t, err)
		require.Equal(t, [][]byte{poison}, pub.published)
	})
	t.Run("success passes through without dead-letter", func(t *testing.T) {
		pub := &fakePublisher{}
		guard := v1.NewDLQGuard(pub, eventsv1.SubjectMatchingDeadletter, 5)
		c := v1.NewApplicationStageConsumer(v1.ApplicationStageConsumerDeps{
			Store: &fakeStageSyncer{}, Outcomes: &fakeOutcomeRecorder{}, DLQ: guard,
		})
		require.NoError(t, c.Handle(context.Background(), map[string]string{"Nats-Redelivery-Count": "9"}, valid))
		require.Empty(t, pub.published)
	})
}
