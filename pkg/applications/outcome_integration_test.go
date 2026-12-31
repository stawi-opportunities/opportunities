//go:build integration

package applications_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func record(t *testing.T, store *applications.OutcomeStore, in applications.OutcomeEventInput) applications.OutcomeRecordResult {
	t.Helper()
	res, err := store.Record(context.Background(), in)
	require.NoError(t, err)
	return res
}

func TestOutcomeStoreIdempotencyTransitionsAndCorrections(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	base := applications.OutcomeEventInput{
		CandidateID: "cand_a", ApplicationID: "app_a", Source: applications.SourceExternal,
		Channel: "online", JobSource: "LinkedIn", Actor: applications.ActorUser,
		Verification: applications.VerificationCandidateReported,
	}
	applied := base
	applied.EventType = applications.OutcomeEventApplied
	applied.Outcome = applications.OutcomeApplied
	applied.OccurredAt = t0
	res := record(t, store, applied)
	require.True(t, res.Recorded)
	require.Equal(t, applications.OutcomeApplied, res.State.CurrentOutcome)
	require.NotNil(t, res.State.AppliedAt)

	// Retry with a new timestamp is still idempotent because the outcome,
	// verification and source did not change.
	applied.OccurredAt = t0.Add(time.Hour)
	res = record(t, store, applied)
	require.False(t, res.Recorded, "retry must not duplicate the applied event")
	n, err := store.CountEvents(ctx, "app_a")
	require.NoError(t, err)
	require.Equal(t, 1, n)

	// Response and interview milestones.
	review := base
	review.EventType = applications.OutcomeEventStageChanged
	review.Outcome = applications.OutcomeInReview
	review.OccurredAt = t0.Add(48 * time.Hour)
	res = record(t, store, review)
	require.True(t, res.Recorded)
	require.NotNil(t, res.State.FirstResponseAt)
	require.Equal(t, t0.Add(48*time.Hour), res.State.FirstResponseAt.UTC())

	interview := base
	interview.EventType = applications.OutcomeEventInterview
	interview.Outcome = applications.OutcomeInterview
	interview.OccurredAt = t0.Add(96 * time.Hour)
	interview.DedupeKey = "interview:iv_1"
	res = record(t, store, interview)
	require.True(t, res.Recorded)
	res = record(t, store, interview)
	require.False(t, res.Recorded, "same interview event key must be idempotent")
	n, _ = store.CountEvents(ctx, "app_a")
	require.Equal(t, 3, n)

	// Terminal outcome.
	reject := base
	reject.EventType = applications.OutcomeEventOutcome
	reject.Outcome = applications.OutcomeNotSelected
	reject.OccurredAt = t0.Add(120 * time.Hour)
	res = record(t, store, reject)
	require.True(t, res.Recorded)
	require.Equal(t, applications.OutcomeNotSelected, res.State.CurrentOutcome)
	require.Equal(t, applications.OutcomeNotSelected, res.State.TerminalOutcome)
	require.NotNil(t, res.State.TerminalAt)

	// Correction back to interview clears the terminal projection but keeps
	// reached milestones and the applied timestamp.
	correct := base
	correct.EventType = applications.OutcomeEventStageChanged
	correct.Outcome = applications.OutcomeInterview
	correct.OccurredAt = t0.Add(144 * time.Hour)
	res = record(t, store, correct)
	require.True(t, res.Recorded)
	require.Equal(t, applications.OutcomeInterview, res.State.CurrentOutcome)
	require.Empty(t, res.State.TerminalOutcome)
	require.Nil(t, res.State.TerminalAt)
	require.NotNil(t, res.State.FirstInterviewAt)
	require.NotNil(t, res.State.AppliedAt)
	events, err := store.ListEventsByCandidate(ctx, "cand_a", 50)
	require.NoError(t, err)
	require.Len(t, events, 5)
	foundCorrection := false
	for _, e := range events {
		if e.EventType == string(applications.OutcomeEventCorrection) {
			foundCorrection = true
		}
	}
	require.True(t, foundCorrection, "terminal reversal must be recorded as a correction")

	// Job closure is an event and marker, not a new current outcome.
	closed := base
	closed.EventType = applications.OutcomeEventJobClosed
	closed.Outcome = applications.OutcomeJobClosed
	closed.OccurredAt = t0.Add(168 * time.Hour)
	res = record(t, store, closed)
	require.True(t, res.Recorded)
	require.Equal(t, applications.OutcomeInterview, res.State.CurrentOutcome)
	require.NotNil(t, res.State.JobClosedAt)
	res = record(t, store, closed)
	require.False(t, res.Recorded)

	// Ownership: another candidate's application is a different row.
	state, err := store.GetState(ctx, "app_a")
	require.NoError(t, err)
	require.Equal(t, "cand_a", state.CandidateID)
	_, err = store.GetState(ctx, "missing")
	require.ErrorIs(t, err, applications.ErrNotFound)
}

func TestOutcomeMetricsBreakdownVerificationAndTime(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// External candidate: applied -> interview (2 days) -> hired reported.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c1", ApplicationID: "a_ext", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationCandidateReported,
		Channel:      "online", JobSource: "LinkedIn", OccurredAt: t0,
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c1", ApplicationID: "a_ext", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventStageChanged, Outcome: applications.OutcomeInterview,
		Verification: applications.VerificationCandidateReported,
		OccurredAt:   t0.Add(48 * time.Hour),
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c1", ApplicationID: "a_ext", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventOutcome, Outcome: applications.OutcomeHired,
		Verification: applications.VerificationCandidateReported,
		OccurredAt:   t0.Add(72 * time.Hour),
	})

	// Stawi Hire candidate: applied -> interview (4 days) -> hired platform.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c2", ApplicationID: "a_hire", Source: applications.SourceStawiHire,
		EventType: applications.OutcomeEventEmployer, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationPlatformConfirmed,
		Channel:      "online", JobSource: "Stawi Hire", OccurredAt: t0,
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c2", ApplicationID: "a_hire", Source: applications.SourceStawiHire,
		EventType: applications.OutcomeEventEmployer, Outcome: applications.OutcomeInterview,
		Verification: applications.VerificationPlatformConfirmed,
		OccurredAt:   t0.Add(96 * time.Hour),
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c2", ApplicationID: "a_hire", Source: applications.SourceStawiHire,
		EventType: applications.OutcomeEventEmployer, Outcome: applications.OutcomeHired,
		Verification: applications.VerificationPlatformConfirmed,
		OccurredAt:   t0.Add(120 * time.Hour),
	})

	// External candidate rejected, job later closed.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c3", ApplicationID: "a_rej", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
		Verification: applications.VerificationCandidateReported,
		Channel:      "phone", OccurredAt: t0,
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c3", ApplicationID: "a_rej", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventOutcome, Outcome: applications.OutcomeNotSelected,
		Verification: applications.VerificationCandidateReported,
		OccurredAt:   t0.Add(24 * time.Hour),
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "c3", ApplicationID: "a_rej", Source: applications.SourceExternal,
		EventType: applications.OutcomeEventJobClosed, Outcome: applications.OutcomeJobClosed,
		OccurredAt: t0.Add(48 * time.Hour),
	})

	m, err := store.Metrics(ctx, t0.Add(-24*time.Hour), t0.Add(240*time.Hour))
	require.NoError(t, err)
	require.Equal(t, int64(3), m.Funnel.Applications)
	require.Equal(t, int64(3), m.Funnel.Applied)
	require.Equal(t, int64(3), m.Funnel.Response)
	require.Equal(t, int64(2), m.Funnel.Interview)
	require.Equal(t, int64(2), m.Funnel.Hired)
	require.Equal(t, int64(1), m.Funnel.JobClosed)
	require.InDelta(t, 1.0, m.ConversionRates.ResponseRate, 1e-9)
	require.InDelta(t, 2.0/3.0, m.ConversionRates.InterviewRate, 1e-4)
	require.InDelta(t, 2.0/3.0, m.ConversionRates.HireRate, 1e-4)
	require.InDelta(t, 1.0/3.0, m.ConversionRates.VerifiedHireRate, 1e-4)
	require.InDelta(t, 1.0/3.0, m.ConversionRates.ReportedHireRate, 1e-4)
	require.Equal(t, int64(1), m.VerifiedVsReported["platform_confirmed"])
	require.Equal(t, int64(2), m.VerifiedVsReported["candidate_reported"])
	require.Equal(t, int64(2), m.CurrentOutcomes["hired"])
	require.Equal(t, int64(1), m.CurrentOutcomes["not_selected"])
	require.Equal(t, int64(3), m.TimeToResponse.Samples)
	require.InDelta(t, 2.0, m.TimeToResponse.MedianDays, 1e-9)
	require.InDelta(t, 7.0/3.0, m.TimeToResponse.AvgDays, 0.01)
	require.Equal(t, int64(2), m.TimeToInterview.Samples)
	require.InDelta(t, 3.0, m.TimeToInterview.AvgDays, 1e-9)

	bySource := map[string]int{}
	for _, s := range m.BySource {
		bySource[s.Source] = int(s.Applications)
		if s.Source == "external" {
			require.Equal(t, int64(1), s.HiredReported)
			require.Equal(t, int64(1), s.JobClosures)
		}
		if s.Source == "stawi_hire" {
			require.Equal(t, int64(1), s.HiredPlatform)
			require.Equal(t, int64(0), s.HiredReported)
		}
	}
	require.Equal(t, 2, bySource["external"])
	require.Equal(t, 1, bySource["stawi_hire"])
	// Breakdown never exposes candidate ids.
	found := false
	for _, b := range m.Breakdowns {
		if b.Source == "stawi_hire" && b.Outcome == "hired" && b.Verification == "platform_confirmed" {
			found = true
			require.Equal(t, int64(1), b.Count)
		}
	}
	require.True(t, found)
}
