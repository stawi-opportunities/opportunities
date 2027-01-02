package applications_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

func TestOutcomeVerificationLevels(t *testing.T) {
	require.Equal(t, applications.OutcomeVerification("candidate_reported"), applications.VerificationCandidateReported)
	require.Equal(t, applications.OutcomeVerification("email_detected"), applications.VerificationEmailDetected)
	require.Equal(t, applications.OutcomeVerification("email_confirmed"), applications.VerificationEmailConfirmed)
	require.Equal(t, applications.OutcomeVerification("ats_reported"), applications.VerificationATSReported)
	require.Equal(t, applications.OutcomeVerification("corroborated"), applications.VerificationCorroborated)

	// The legacy constant name and stored value both map to ats_reported.
	require.Equal(t, applications.VerificationATSReported, applications.VerificationPlatformConfirmed)
	require.Equal(t, applications.VerificationATSReported,
		applications.NormalizeOutcomeVerification(applications.LegacyVerificationPlatformConfirmed))
	require.True(t, applications.VerificationPlatformConfirmed.Valid())
	require.False(t, applications.OutcomeVerification("unknown").Valid())
}

func TestNormalizedATSEventShape(t *testing.T) {
	event := applications.NormalizedATSEvent{
		Provider: "greenhouse", ConnectionID: "conn_1", ExternalEventID: "evt_1",
		ExternalCandidateID: "cand_ext", ExternalJobID: "job_ext",
		ApplicationID: "app_1", CandidateID: "cand_1",
		Stage:          applications.OutcomeInterview,
		OccurredAt:     time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		LinkConfidence: 0.9,
	}
	raw, err := json.Marshal(event)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	for _, field := range []string{
		"provider", "connection_id", "external_event_id", "external_candidate_id",
		"external_job_id", "application_id", "candidate_id", "stage", "occurred_at",
		"link_confidence",
	} {
		require.Contains(t, got, field)
	}
	require.Equal(t, "interview", got["stage"])
}
