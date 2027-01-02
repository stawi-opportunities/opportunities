package models

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewApplicationStageOutbox_SeekerVisiblePayloadOnly(t *testing.T) {
	when := time.Date(2027, 1, 2, 10, 30, 0, 0, time.UTC)
	a := &Application{
		JobID: "job-1", ProfileID: "seeker-1", CandidateID: "candidate-internal",
		Stage: StageInterview, Summary: "employer private summary", Score: 91.5,
		ConsentText: "consent wording", CoverNote: "private cover note",
		StageRevision: 3,
	}
	a.ID = "app-1"
	a.TenantID, a.PartitionID = "tenant-1", "partition-1"
	ev := &StageEvent{
		FromStage: StageScreen, ToStage: StageInterview,
		ActorProfileID: "recruiter-1", Note: "employer private note",
	}

	row, err := NewApplicationStageOutbox(a, ev, when)
	require.NoError(t, err)
	require.Equal(t, "ats_application_stage_outbox", row.TableName())
	require.Equal(t, a.ID, row.ApplicationID)
	require.Equal(t, int64(3), row.Revision)
	require.Equal(t, OutboxPending, row.Status)
	require.Equal(t, "application.stage:app-1:3", row.IdempotencyKey)
	require.Equal(t, a.TenantID, row.TenantID)
	require.Equal(t, a.PartitionID, row.PartitionID)
	require.NotEmpty(t, row.ID)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.PayloadJSON), &payload))
	require.Len(t, payload, 10, "payload must carry only seeker-visible fields")
	require.ElementsMatch(t, []string{
		"event_id", "tenant_id", "partition_id", "application_id",
		"profile_id", "job_id", "from_stage", "to_stage", "revision", "occurred_at",
	}, mapKeys(payload))
	require.Equal(t, row.ID, payload["event_id"])
	require.Equal(t, "tenant-1", payload["tenant_id"])
	require.Equal(t, "partition-1", payload["partition_id"])
	require.Equal(t, "app-1", payload["application_id"])
	require.Equal(t, "seeker-1", payload["profile_id"])
	require.Equal(t, "job-1", payload["job_id"])
	require.Equal(t, StageScreen, payload["from_stage"])
	require.Equal(t, StageInterview, payload["to_stage"])
	require.Equal(t, float64(3), payload["revision"])
	require.Equal(t, when, mustTime(t, payload["occurred_at"]))
	for _, secret := range []string{
		"employer private note", "employer private summary", "private cover note",
		"consent wording", "candidate-internal", "recruiter-1", "91.5",
	} {
		require.False(t, strings.Contains(row.PayloadJSON, secret), "payload leaked %q", secret)
	}
}

func TestNewApplicationStageOutbox_RequiresApplicationAndEvent(t *testing.T) {
	_, err := NewApplicationStageOutbox(nil, &StageEvent{}, time.Now())
	require.Error(t, err)
	_, err = NewApplicationStageOutbox(&Application{}, nil, time.Now())
	require.Error(t, err)
}

func mapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func mustTime(t *testing.T, v any) time.Time {
	t.Helper()
	s, ok := v.(string)
	require.True(t, ok, "occurred_at must be a string")
	got, err := time.Parse(time.RFC3339Nano, s)
	require.NoError(t, err)
	return got
}
