//go:build integration

package v1_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	matchingv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/matching/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

func (s *TrackerSuite) stageFallbackConsumer() *matchingv1.ApplicationStageConsumer {
	return matchingv1.NewApplicationStageConsumer(matchingv1.ApplicationStageConsumerDeps{
		Store: s.store, Outcomes: s.deps.Outcomes,
	})
}

func (s *TrackerSuite) deliverStage(t *testing.T, ev eventsv1.ApplicationStageChangedV1) {
	t.Helper()
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectApplicationStageChanged, ev))
	require.NoError(t, err)
	require.NoError(t, s.stageFallbackConsumer().Handle(s.ctx, nil, raw))
}

func (s *TrackerSuite) outcomeEventsByKey(candidate string) map[string]applications.OutcomeEventRecord {
	t := s.T()
	rows, err := s.deps.Outcomes.ListEventsByCandidate(s.ctx, candidate, 50)
	require.NoError(t, err)
	out := make(map[string]applications.OutcomeEventRecord, len(rows))
	for _, row := range rows {
		out[row.DedupeKey] = row
	}
	return out
}

func (s *TrackerSuite) TestTrackerPullFallback_SharesStreamDedupeKeys_PullThenStream() {
	candidate := "cand_fallback_pull"
	applied := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	changed := applied.Add(48 * time.Hour)
	row := account.OnSiteApplication{
		ID: "hire_pull_first", JobID: "job_pull_first", JobTitle: "Nurse", Employer: "Afya",
		Stage: "screen", Status: "active", AppliedAt: &applied, LastChangeAt: &changed,
		StageRevision: 1,
	}
	s.hire.byProfile[candidate] = []account.OnSiteApplication{row}

	// Pull fills the gap when the stream has not delivered: one milestone at
	// the shared ATS application + revision key, verified ats_reported.
	items := s.list(candidate)
	s.Require().Len(items, 1)
	appID := items[0].ApplicationID
	s.Equal("ats_reported", items[0].OutcomeVerification)
	s.Equal("in_review", items[0].Outcome)

	events := s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 1)
	key := eventsv1.ApplicationStageDedupeKey(row.ID, 1)
	ev, ok := events[key]
	s.Require().True(ok, "pull fallback must use the stream dedupe key")
	s.Equal(string(applications.VerificationATSReported), ev.Verification)
	s.Equal(string(applications.OutcomeInReview), ev.Outcome)

	// Repeated tracker reads write no duplicate milestone.
	_ = s.list(candidate)
	_ = s.list(candidate)
	s.Require().Len(s.outcomeEventsByKey(candidate), 1)

	// The stream later delivers the same revision; the ledger dedupes it.
	s.deliverStage(s.T(), eventsv1.ApplicationStageChangedV1{
		EventID: "evt-pull-first-1", ApplicationID: row.ID, ProfileID: candidate, JobID: row.JobID,
		FromStage: "applied", ToStage: "screen", Revision: 1, OccurredAt: changed,
	})
	events = s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 1, "later stream delivery must not duplicate the pull milestone")
	s.Equal(ev.EventID, events[key].EventID)

	// A later ATS revision missed by the stream is filled by the next pull
	// with a new key, and another track read stays idempotent.
	next := changed.Add(time.Hour)
	row.Stage = "interview"
	row.LastChangeAt = &next
	row.StageRevision = 2
	s.hire.byProfile[candidate] = []account.OnSiteApplication{row}
	_ = s.list(candidate)
	_ = s.list(candidate)
	events = s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 2)
	key2 := eventsv1.ApplicationStageDedupeKey(row.ID, 2)
	ev2, ok := events[key2]
	s.Require().True(ok, "next pull revision should record its own milestone")
	s.Equal(string(applications.OutcomeInterview), ev2.Outcome)
	s.Equal(string(applications.VerificationATSReported), ev2.Verification)

	// Stream delivery for the revision the pull already recorded is a no-op.
	s.deliverStage(s.T(), eventsv1.ApplicationStageChangedV1{
		EventID: "evt-pull-first-2", ApplicationID: row.ID, ProfileID: candidate, JobID: row.JobID,
		FromStage: "screen", ToStage: "interview", Revision: 2, OccurredAt: next,
	})
	events = s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 2, "stream must not duplicate the later pull milestone either")
	s.Equal(ev2.EventID, events[key2].EventID)

	state, err := s.deps.Outcomes.GetState(s.ctx, appID)
	s.Require().NoError(err)
	s.Equal(applications.OutcomeInterview, state.CurrentOutcome)
	s.Equal(applications.VerificationATSReported, state.Verification)
}

func (s *TrackerSuite) TestTrackerPullFallback_SharesStreamDedupeKeys_StreamThenPull() {
	candidate := "cand_fallback_stream"
	applied := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	changed := applied.Add(48 * time.Hour)

	// The stream records the milestone and tracker row first.
	s.deliverStage(s.T(), eventsv1.ApplicationStageChangedV1{
		EventID: "evt-stream-first-2", ApplicationID: "hire_stream_first",
		ProfileID: candidate, JobID: "job_stream_first",
		FromStage: "screen", ToStage: "interview", Revision: 2, OccurredAt: changed,
	})
	events := s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 1)

	// The tracker pull sees the same ATS revision and must not duplicate it.
	s.hire.byProfile[candidate] = []account.OnSiteApplication{{
		ID: "hire_stream_first", JobID: "job_stream_first", JobTitle: "Nurse", Employer: "Afya",
		Stage: "interview", Status: "active", AppliedAt: &applied, LastChangeAt: &changed,
		StageRevision: 2,
	}}
	items := s.list(candidate)
	s.Require().Len(items, 1)
	s.Equal("interview", items[0].Outcome)
	s.Equal("ats_reported", items[0].OutcomeVerification)

	_ = s.list(candidate)
	_ = s.list(candidate)
	events = s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 1, "pull fallback must not duplicate a stream milestone")
	key := eventsv1.ApplicationStageDedupeKey("hire_stream_first", 2)
	ev, ok := events[key]
	s.Require().True(ok)
	s.Equal(string(applications.VerificationATSReported), ev.Verification)
	s.Equal(string(applications.OutcomeInterview), ev.Outcome)

	state, err := s.deps.Outcomes.GetState(s.ctx, items[0].ApplicationID)
	s.Require().NoError(err)
	s.Equal(applications.OutcomeInterview, state.CurrentOutcome)
	s.Equal(applications.VerificationATSReported, state.Verification)
}

func (s *TrackerSuite) TestTrackerPullFallback_LegacyATSWithoutStageRevisionDedupesRepeatedPulls() {
	candidate := "cand_fallback_legacy"
	applied := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	changed := applied.Add(48 * time.Hour)
	s.hire.byProfile[candidate] = []account.OnSiteApplication{{
		ID: "hire_legacy", JobID: "job_legacy", JobTitle: "Nurse", Employer: "Afya",
		Stage: "offer", Status: "active", AppliedAt: &applied, LastChangeAt: &changed,
	}}

	items := s.list(candidate)
	s.Require().Len(items, 1)
	s.Equal("offer", items[0].Outcome)
	s.Equal("ats_reported", items[0].OutcomeVerification)

	events := s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 1)
	var legacyKey string
	for k := range events {
		legacyKey = k
	}
	s.True(len(legacyKey) > len("hire:") && legacyKey[:len("hire:")] == "hire:",
		"older ATS payload keeps the legacy tracker key, got %q", legacyKey)
	s.Equal(string(applications.OutcomeOffer), events[legacyKey].Outcome)
	s.Equal(string(applications.VerificationATSReported), events[legacyKey].Verification)

	_ = s.list(candidate)
	_ = s.list(candidate)
	events = s.outcomeEventsByKey(candidate)
	s.Require().Len(events, 1, "repeated pulls of an older ATS row must dedupe")
	s.Contains(events, legacyKey)
}
