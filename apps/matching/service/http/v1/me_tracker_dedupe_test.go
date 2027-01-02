package v1

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

func TestHireOutcomeDedupeKey_UsesStreamKeyWhenRevisionReported(t *testing.T) {
	t.Parallel()
	at := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	synced := &applications.Application{ApplicationID: "local-tracker-app"}
	row := account.OnSiteApplication{
		ID: "ats-app-1", Stage: "screen", Status: "active", StageRevision: 4,
		LastChangeAt: &at,
	}

	got := hireOutcomeDedupeKey(row, synced, string(applications.OutcomeInReview), at)
	require.Equal(t, eventsv1.ApplicationStageDedupeKey("ats-app-1", 4), got)
	require.Equal(t, "ats_stage:ats-app-1:4", got)

	// The same ATS application revision yields the same key regardless of the
	// tracker row's timestamp or local id, so stream and fallback converge.
	later := at.Add(3 * time.Hour)
	row.LastChangeAt = &later
	require.Equal(t, got, hireOutcomeDedupeKey(row, &applications.Application{ApplicationID: "other-local"}, string(applications.OutcomeInReview), later))

	// A newer revision is a new milestone key.
	row.StageRevision = 5
	require.NotEqual(t, got, hireOutcomeDedupeKey(row, synced, string(applications.OutcomeInterview), later))
}

func TestHireOutcomeDedupeKey_LegacyPayloadRetainsTrackerKey(t *testing.T) {
	t.Parallel()
	at := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	synced := &applications.Application{ApplicationID: "local-tracker-app"}
	row := account.OnSiteApplication{
		ID: "ats-app-legacy", Stage: "offer", Status: "active", StageRevision: 0,
		LastChangeAt: &at,
	}

	got := hireOutcomeDedupeKey(row, synced, string(applications.OutcomeOffer), at)
	require.Equal(t, "hire:local-tracker-app:offer:offer:active:2027-01-02T10:00:00Z", got)
	require.NotContains(t, got, "ats_stage:")

	// Repeated reads of the same older ATS row dedupe to one key.
	require.Equal(t, got, hireOutcomeDedupeKey(row, synced, string(applications.OutcomeOffer), at.UTC()))
}
