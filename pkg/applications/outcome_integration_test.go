//go:build integration

package applications_test

import (
	"context"
	"sync"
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

func TestOutcomeStoreConcurrentDuplicateMilestoneRecordedOnce(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	in := applications.OutcomeEventInput{
		CandidateID: "cand_concurrent", ApplicationID: "app_concurrent_dup",
		Source: applications.SourceExternal, Channel: "online",
		EventType: applications.OutcomeEventInterview, Outcome: applications.OutcomeInterview,
		Verification: applications.VerificationCandidateReported, Actor: applications.ActorUser,
		OccurredAt: t0.Add(2 * time.Hour), DedupeKey: "interview:concurrent-dup",
	}

	const workers = 12
	start := make(chan struct{})
	type result struct {
		res applications.OutcomeRecordResult
		err error
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := store.Record(ctx, in)
			results <- result{res: res, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	recorded := 0
	for r := range results {
		require.NoError(t, r.err)
		require.Equal(t, "app_concurrent_dup", r.res.State.ApplicationID)
		if r.res.Recorded {
			recorded++
		}
	}
	require.Equal(t, 1, recorded, "one dedupe key records one milestone")
	n, err := store.CountEvents(ctx, "app_concurrent_dup")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	state, err := store.GetState(ctx, "app_concurrent_dup")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.NotNil(t, state.FirstInterviewAt)
}

func TestOutcomeStoreConcurrentNoopOutcomeRecordsOnce(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	const workers = 10
	start := make(chan struct{})
	errs := make(chan error, workers)
	recorded := make(chan bool, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			res, err := store.Record(ctx, applications.OutcomeEventInput{
				CandidateID: "cand_concurrent", ApplicationID: "app_concurrent_noop",
				Source: applications.SourceExternal, Channel: "online",
				EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
				Verification: applications.VerificationCandidateReported, Actor: applications.ActorUser,
				OccurredAt: t0.Add(time.Duration(i) * time.Minute),
			})
			errs <- err
			recorded <- res.Recorded
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	close(recorded)

	for err := range errs {
		require.NoError(t, err)
	}
	trueCount := 0
	for ok := range recorded {
		if ok {
			trueCount++
		}
	}
	require.Equal(t, 1, trueCount, "the first applied event wins; concurrent retries are no-ops")
	n, err := store.CountEvents(ctx, "app_concurrent_noop")
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

func TestOutcomeStoreConcurrentDistinctMilestonesLoseNoUpdates(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	inputs := []applications.OutcomeEventInput{
		{
			CandidateID: "cand_concurrent", ApplicationID: "app_concurrent_updates",
			Source: applications.SourceExternal, EventType: applications.OutcomeEventApplied,
			Outcome: applications.OutcomeApplied, Verification: applications.VerificationCandidateReported,
			OccurredAt: t0,
		},
		{
			CandidateID: "cand_concurrent", ApplicationID: "app_concurrent_updates",
			Source: applications.SourceExternal, EventType: applications.OutcomeEventStageChanged,
			Outcome: applications.OutcomeInReview, Verification: applications.VerificationCandidateReported,
			OccurredAt: t0.Add(time.Hour),
		},
		{
			CandidateID: "cand_concurrent", ApplicationID: "app_concurrent_updates",
			Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
			Outcome: applications.OutcomeInterview, Verification: applications.VerificationCandidateReported,
			OccurredAt: t0.Add(2 * time.Hour),
		},
		{
			CandidateID: "cand_concurrent", ApplicationID: "app_concurrent_updates",
			Source: applications.SourceExternal, EventType: applications.OutcomeEventOffer,
			Outcome: applications.OutcomeOffer, Verification: applications.VerificationCandidateReported,
			OccurredAt: t0.Add(3 * time.Hour),
		},
	}

	start := make(chan struct{})
	errs := make(chan error, len(inputs))
	recorded := make(chan bool, len(inputs))
	var wg sync.WaitGroup
	for _, in := range inputs {
		wg.Add(1)
		go func(in applications.OutcomeEventInput) {
			defer wg.Done()
			<-start
			res, err := store.Record(ctx, in)
			errs <- err
			recorded <- res.Recorded
		}(in)
	}
	close(start)
	wg.Wait()
	close(errs)
	close(recorded)

	for err := range errs {
		require.NoError(t, err)
	}
	for ok := range recorded {
		require.True(t, ok, "each distinct transition must be recorded")
	}
	n, err := store.CountEvents(ctx, "app_concurrent_updates")
	require.NoError(t, err)
	require.Equal(t, len(inputs), n)
	state, err := store.GetState(ctx, "app_concurrent_updates")
	require.NoError(t, err)
	require.NotNil(t, state.AppliedAt, "applied timestamp must not be lost under contention")
	require.NotNil(t, state.FirstResponseAt, "response milestone must not be lost under contention")
	require.NotNil(t, state.FirstInterviewAt, "interview milestone must not be lost under contention")
	require.NotNil(t, state.FirstOfferAt, "offer milestone must not be lost under contention")
	require.Contains(t, []applications.Outcome{
		applications.OutcomeApplied, applications.OutcomeInReview,
		applications.OutcomeInterview, applications.OutcomeOffer,
	}, applications.Outcome(state.CurrentOutcome))
}

func TestOutcomeStoreEvidenceLevelsAndLegacyMapping(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// The legacy input value maps to ats_reported and records only the new
	// level (for both the event and the projection).
	legacy := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_levels", ApplicationID: "app_legacy",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: "platform_confirmed",
		OccurredAt: t0,
	})
	require.True(t, legacy.Recorded)
	require.Equal(t, applications.VerificationATSReported, legacy.State.Verification)
	state, err := store.GetState(ctx, "app_legacy")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationATSReported, state.Verification)
	events, err := store.ListEventsByCandidate(ctx, "cand_levels", 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, string(applications.VerificationATSReported), events[0].Verification)

	// Every evidence level is accepted and stored as given.
	for i, level := range []applications.OutcomeVerification{
		applications.VerificationCandidateReported,
		applications.VerificationEmailDetected,
		applications.VerificationEmailConfirmed,
		applications.VerificationATSReported,
		applications.VerificationCorroborated,
	} {
		res := record(t, store, applications.OutcomeEventInput{
			CandidateID: "cand_levels", ApplicationID: "app_level_" + string(rune('a'+i)),
			Source: applications.SourceExternal, EventType: applications.OutcomeEventStageChanged,
			Outcome: applications.OutcomeInterview, Verification: level, OccurredAt: t0,
		})
		require.True(t, res.Recorded)
		require.Equal(t, level, res.State.Verification)
	}
}

func TestOutcomeStoreCandidateReadsAndStrongerEvidenceIsNotDowngraded(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// Existing employer/ATS evidence for an interview milestone.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_read", ApplicationID: "app_read",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		Actor: applications.ActorSystem, OccurredAt: t0, DedupeKey: "ats:interview:app_read",
	})

	// A later automated email detection for the same milestone is recorded as
	// ledger history but must not lower the application's ats_reported level.
	detected := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_read", ApplicationID: "app_read",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailDetected,
		Actor: applications.ActorSystem, OccurredAt: t0.Add(time.Hour), DedupeKey: "email:detected:app_read",
		Data: map[string]any{"kind": "interview_invite", "confidence": 0.72, "signal_id": "sig_read"},
	})
	require.True(t, detected.Recorded)
	require.Equal(t, applications.VerificationATSReported, detected.State.Verification,
		"weaker email evidence must not overwrite stronger ats_reported verification")

	state, err := store.GetStateForCandidate(ctx, "cand_read", "app_read")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationATSReported, state.Verification)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)

	// Candidate-scoped reads return both ledger rows for the owner only.
	events, err := store.ListEventsByApplication(ctx, "cand_read", "app_read", 10)
	require.NoError(t, err)
	require.Len(t, events, 2)
	verifications := map[string]bool{}
	for _, ev := range events {
		verifications[ev.Verification] = true
	}
	require.True(t, verifications[string(applications.VerificationATSReported)])
	require.True(t, verifications[string(applications.VerificationEmailDetected)])

	_, err = store.GetStateForCandidate(ctx, "cand_other", "app_read")
	require.ErrorIs(t, err, applications.ErrNotFound)
	otherEvents, err := store.ListEventsByApplication(ctx, "cand_other", "app_read", 10)
	require.NoError(t, err)
	require.Empty(t, otherEvents)

	states, err := store.ListStatesByCandidate(ctx, "cand_read")
	require.NoError(t, err)
	require.Contains(t, states, "app_read")
	otherStates, err := store.ListStatesByCandidate(ctx, "cand_other")
	require.NoError(t, err)
	require.Empty(t, otherStates)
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
	require.Equal(t, int64(1), m.VerifiedVsReported["ats_reported"])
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
		if b.Source == "stawi_hire" && b.Outcome == "hired" && b.Verification == "ats_reported" {
			found = true
			require.Equal(t, int64(1), b.Count)
		}
	}
	require.True(t, found)
}
