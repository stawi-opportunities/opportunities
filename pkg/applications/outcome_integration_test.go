//go:build integration

package applications_test

import (
	"context"
	"os"
	"path/filepath"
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
	// independent history and fuses the milestone to corroborated; it must
	// never lower the application's evidence level.
	detected := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_read", ApplicationID: "app_read",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailDetected,
		Actor: applications.ActorSystem, OccurredAt: t0.Add(time.Hour), DedupeKey: "email:detected:app_read",
		Data: map[string]any{"kind": "interview_invite", "confidence": 0.72, "signal_id": "sig_read"},
	})
	require.True(t, detected.Recorded)
	require.Equal(t, applications.VerificationCorroborated, detected.State.Verification,
		"independent ATS and email evidence fuse to corroborated")

	// A later weaker candidate report for the same milestone cannot downgrade
	// the fused corroborated level.
	weaker := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_read", ApplicationID: "app_read",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationCandidateReported,
		Actor: applications.ActorUser, OccurredAt: t0.Add(2 * time.Hour), DedupeKey: "candidate:interview:app_read",
	})
	require.True(t, weaker.Recorded)
	require.Equal(t, applications.VerificationCorroborated, weaker.State.Verification,
		"weaker evidence must not lower the fused level")

	state, err := store.GetStateForCandidate(ctx, "cand_read", "app_read")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationCorroborated, state.Verification)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)

	// Candidate-scoped reads return all ledger rows for the owner only.
	events, err := store.ListEventsByApplication(ctx, "cand_read", "app_read", 10)
	require.NoError(t, err)
	require.Len(t, events, 3)
	verifications := map[string]bool{}
	for _, ev := range events {
		verifications[ev.Verification] = true
	}
	require.True(t, verifications[string(applications.VerificationATSReported)])
	require.True(t, verifications[string(applications.VerificationEmailDetected)])
	require.True(t, verifications[string(applications.VerificationCandidateReported)])

	milestones, err := store.ListMilestonesByApplication(ctx, "cand_read", "app_read")
	require.NoError(t, err)
	require.Len(t, milestones, 1)
	require.Equal(t, string(applications.VerificationCorroborated), milestones[0].FusedVerification)
	otherMilestones, err := store.ListMilestonesByApplication(ctx, "cand_other", "app_read")
	require.NoError(t, err)
	require.Empty(t, otherMilestones)
	otherEvidence, err := store.ListEvidenceByApplication(ctx, "cand_other", "app_read")
	require.NoError(t, err)
	require.Empty(t, otherEvidence)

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

func milestoneByOutcome(t *testing.T, store *applications.OutcomeStore, candidateID, applicationID string) map[string]applications.OutcomeMilestoneRecord {
	t.Helper()
	rows, err := store.ListMilestonesByApplication(context.Background(), candidateID, applicationID)
	require.NoError(t, err)
	out := make(map[string]applications.OutcomeMilestoneRecord, len(rows))
	for _, row := range rows {
		out[row.Outcome] = row
	}
	return out
}

func TestOutcomeStoreFusesAtsAndEmailEvidenceIdempotently(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	ats := applications.OutcomeEventInput{
		CandidateID: "cand_fuse", ApplicationID: "app_fuse",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		Actor: applications.ActorSystem, OccurredAt: t0, DedupeKey: "ats_stage:evt-fuse:1",
		Provider: "stawi_hire", ConnectionID: "tenant:partition", ExternalEventID: "evt-fuse", Revision: 1,
	}
	res := record(t, store, ats)
	require.True(t, res.Recorded)
	require.Equal(t, applications.VerificationATSReported, res.State.Verification)

	email := applications.OutcomeEventInput{
		CandidateID: "cand_fuse", ApplicationID: "app_fuse",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailDetected,
		Actor: applications.ActorSystem, OccurredAt: t0.Add(time.Hour),
		DedupeKey:           "email_signal:conn-fuse:msg-fuse:detected",
		MailboxConnectionID: "conn-fuse", MailboxMessageID: "msg-fuse",
		Data: map[string]any{"kind": "interview_invite", "confidence": 0.72, "signal_id": "sig-fuse"},
	}
	res = record(t, store, email)
	require.True(t, res.Recorded)
	require.Equal(t, applications.VerificationCorroborated, res.State.Verification)

	// Replaying the same mailbox item writes neither a second event nor a
	// second evidence row or milestone.
	res = record(t, store, email)
	require.False(t, res.Recorded)
	n, err := store.CountEvents(ctx, "app_fuse")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	evidence, err := store.ListEvidenceByApplication(ctx, "cand_fuse", "app_fuse")
	require.NoError(t, err)
	require.Len(t, evidence, 2)
	foundMailbox := false
	for _, ev := range evidence {
		if ev.EvidenceKey == "email:conn-fuse:msg-fuse" {
			foundMailbox = true
			require.Equal(t, applications.EvidenceKindEmail, ev.SourceKind)
			require.Equal(t, "msg-fuse", ev.MailboxMessageID)
		}
	}
	require.True(t, foundMailbox)
	milestones := milestoneByOutcome(t, store, "cand_fuse", "app_fuse")
	require.Len(t, milestones, 1)
	require.Equal(t, string(applications.VerificationCorroborated), milestones["interview"].FusedVerification)
	require.Equal(t, applications.MilestoneStatusActive, milestones["interview"].Status)
	require.True(t, milestones["interview"].Counted)

	// A later weaker candidate report for the same milestone cannot lower
	// the fused corroborated level.
	weaker := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_fuse", ApplicationID: "app_fuse",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventStageChanged,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationCandidateReported,
		Actor: applications.ActorUser, OccurredAt: t0.Add(2 * time.Hour), DedupeKey: "candidate:fuse:weaker",
	})
	require.True(t, weaker.Recorded)
	require.Equal(t, applications.VerificationCorroborated, weaker.State.Verification)
	state, err := store.GetStateForCandidate(ctx, "cand_fuse", "app_fuse")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationCorroborated, state.Verification)

	// Ownership/privacy: another candidate sees no milestones or evidence.
	otherMilestones, err := store.ListMilestonesByApplication(ctx, "cand_other", "app_fuse")
	require.NoError(t, err)
	require.Empty(t, otherMilestones)
	otherEvidence, err := store.ListEvidenceByApplication(ctx, "cand_other", "app_fuse")
	require.NoError(t, err)
	require.Empty(t, otherEvidence)
}

func TestOutcomeStoreFusionOutOfOrderKeepsHistoryAndLatestStage(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// Newer offer arrives before the older interview.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_ooo", ApplicationID: "app_ooo",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeOffer, Verification: applications.VerificationATSReported,
		OccurredAt: t0.Add(3 * time.Hour), DedupeKey: "ats_stage:evt-offer:3",
		Provider: "stawi_hire", ConnectionID: "conn-ooo", ExternalEventID: "evt-offer", Revision: 3,
	})
	res := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_ooo", ApplicationID: "app_ooo",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: t0.Add(2 * time.Hour), DedupeKey: "ats_stage:evt-interview:2",
		Provider: "stawi_hire", ConnectionID: "conn-ooo", ExternalEventID: "evt-interview", Revision: 2,
	})
	require.True(t, res.Recorded)
	require.Equal(t, applications.OutcomeOffer, res.State.CurrentOutcome, "older stage stays history, not current")
	require.Equal(t, applications.VerificationATSReported, res.State.Verification)
	n, err := store.CountEvents(ctx, "app_ooo")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	milestones := milestoneByOutcome(t, store, "cand_ooo", "app_ooo")
	require.Contains(t, milestones, "interview")
	require.Contains(t, milestones, "offer")
	require.Equal(t, string(applications.VerificationATSReported), milestones["interview"].FusedVerification)
	require.Equal(t, string(applications.VerificationATSReported), milestones["offer"].FusedVerification)

	// Email agreeing on the older milestone still fuses that milestone
	// without regressing the current offer stage.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_ooo", ApplicationID: "app_ooo",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailConfirmed,
		OccurredAt: t0.Add(150 * time.Minute), DedupeKey: "email_signal:conn-ooo:msg-int:confirmed",
		MailboxConnectionID: "conn-ooo", MailboxMessageID: "msg-int",
	})
	state, err := store.GetState(ctx, "app_ooo")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeOffer, state.CurrentOutcome)
	require.Equal(t, applications.VerificationATSReported, state.Verification)
	milestones = milestoneByOutcome(t, store, "cand_ooo", "app_ooo")
	require.Equal(t, string(applications.VerificationCorroborated), milestones["interview"].FusedVerification)

	// At equal occurrence time a lower revision cannot replace a newer one.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_ooo", ApplicationID: "app_ooo_rev",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-rev:2", Revision: 2,
		Provider: "stawi_hire", ConnectionID: "conn-rev", ExternalEventID: "evt-rev-2",
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_ooo", ApplicationID: "app_ooo_rev",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeOffer, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-rev:1", Revision: 1,
		Provider: "stawi_hire", ConnectionID: "conn-rev", ExternalEventID: "evt-rev-1",
	})
	state, err = store.GetState(ctx, "app_ooo_rev")
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
}

func TestOutcomeStoreFusionConflictDisputedAndATSProvisional(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_conflict", ApplicationID: "app_conflict",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-conflict-int:1",
		Provider: "stawi_hire", ConnectionID: "conn-conflict", ExternalEventID: "evt-conflict-int",
	})
	res := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_conflict", ApplicationID: "app_conflict",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventOutcome,
		Outcome: applications.OutcomeNotSelected, Verification: applications.VerificationEmailDetected,
		OccurredAt: t0, DedupeKey: "email_signal:conn-conflict:msg-reject:detected",
		MailboxConnectionID: "conn-conflict", MailboxMessageID: "msg-reject",
	})
	require.True(t, res.Recorded)
	require.Equal(t, applications.OutcomeInterview, res.State.CurrentOutcome,
		"ATS event sets the provisional seeker-facing stage on conflict")
	require.Equal(t, applications.VerificationATSReported, res.State.Verification)
	require.True(t, res.State.Disputed)
	require.True(t, res.State.Provisional)
	require.Equal(t, applications.ConflictReasonEmailATSDisagreement, res.State.ConflictReason)

	milestones := milestoneByOutcome(t, store, "cand_conflict", "app_conflict")
	require.True(t, milestones["interview"].Disputed)
	require.True(t, milestones["not_selected"].Disputed)

	// Verified/public counts pause for the disputed milestone.
	metrics, err := store.Metrics(ctx, t0.Add(-time.Hour), t0.Add(24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, int64(1), metrics.Disputed)
	require.Equal(t, int64(0), metrics.VerifiedVsReported["ats_reported"])
	require.Equal(t, int64(1), metrics.VerifiedVsReported["disputed"])

	// A later email agreeing with the ATS milestone resolves the conflict and
	// corroborates the interview.
	res = record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_conflict", ApplicationID: "app_conflict",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailConfirmed,
		OccurredAt: t0.Add(time.Hour), DedupeKey: "email_signal:conn-conflict:msg-int:confirmed",
		MailboxConnectionID: "conn-conflict", MailboxMessageID: "msg-int",
	})
	require.True(t, res.Recorded)
	require.False(t, res.State.Disputed)
	require.False(t, res.State.Provisional)
	require.Equal(t, applications.OutcomeInterview, res.State.CurrentOutcome)
	require.Equal(t, applications.VerificationCorroborated, res.State.Verification)
	milestones = milestoneByOutcome(t, store, "cand_conflict", "app_conflict")
	require.False(t, milestones["interview"].Disputed)
	require.Equal(t, string(applications.VerificationCorroborated), milestones["interview"].FusedVerification)

	// Different stages at different times are normal progression, not a
	// conflict: the later email rejection becomes current and nothing is
	// disputed.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_prog", ApplicationID: "app_prog",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-prog-int:1",
		Provider: "stawi_hire", ConnectionID: "conn-prog", ExternalEventID: "evt-prog-int",
	})
	res = record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_prog", ApplicationID: "app_prog",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventOutcome,
		Outcome: applications.OutcomeNotSelected, Verification: applications.VerificationEmailDetected,
		OccurredAt: t0.Add(time.Hour), DedupeKey: "email_signal:conn-prog:msg-reject:detected",
		MailboxConnectionID: "conn-prog", MailboxMessageID: "msg-reject",
	})
	require.Equal(t, applications.OutcomeNotSelected, res.State.CurrentOutcome)
	require.Equal(t, applications.VerificationEmailDetected, res.State.Verification)
	require.False(t, res.State.Disputed)
}

func TestOutcomeStoreFusionEmailOnlyNotVerifiedAndDisputedNotMoney(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	windowStart, windowEnd := t0.Add(-time.Hour), t0.Add(48*time.Hour)

	// Email-only hire is tracked for the seeker but never counts as a
	// verified hire.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_email_only", ApplicationID: "app_email_only",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventOutcome,
		Outcome: applications.OutcomeHired, Verification: applications.VerificationEmailConfirmed,
		OccurredAt: t0, DedupeKey: "email_signal:conn-e:msg-hire:confirmed",
		MailboxConnectionID: "conn-e", MailboxMessageID: "msg-hire",
	})
	// ATS hire counts as verified.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_ats", ApplicationID: "app_ats",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeHired, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-hire:1",
		Provider: "stawi_hire", ConnectionID: "conn-a", ExternalEventID: "evt-hire",
	})
	// A disputed ATS hire is paused from verified counts.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_disputed", ApplicationID: "app_disputed",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeHired, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-disputed-hire:1",
		Provider: "stawi_hire", ConnectionID: "conn-d", ExternalEventID: "evt-disputed-hire",
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_disputed", ApplicationID: "app_disputed",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventOutcome,
		Outcome: applications.OutcomeNotSelected, Verification: applications.VerificationEmailDetected,
		OccurredAt: t0, DedupeKey: "email_signal:conn-d:msg-rej:detected",
		MailboxConnectionID: "conn-d", MailboxMessageID: "msg-rej",
	})

	metrics, err := store.Metrics(ctx, windowStart, windowEnd)
	require.NoError(t, err)
	require.Equal(t, int64(3), metrics.Funnel.Hired)
	require.Equal(t, int64(1), metrics.VerifiedVsReported["email_confirmed"])
	require.Equal(t, int64(1), metrics.VerifiedVsReported["ats_reported"])
	require.Equal(t, int64(1), metrics.VerifiedVsReported["disputed"])
	require.Equal(t, int64(1), metrics.Disputed)
	source := map[string]applications.OutcomeSourceSummary{}
	for _, s := range metrics.BySource {
		source[s.Source] = s
	}
	require.Equal(t, int64(1), source["stawi_hire"].HiredPlatform, "disputed ATS hire is not counted as verified")
}

func TestOutcomeStoreFusionCancellationAndRetractionCorrections(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// Interview cancellation removes the milestone from counted funnels; a
	// later rescheduled interview restores it. Both stay in ledger history.
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_cancel", ApplicationID: "app_cancel",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-cancel-int:1",
		Provider: "stawi_hire", ConnectionID: "conn-cancel", ExternalEventID: "evt-cancel-int",
	})
	res := record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_cancel", ApplicationID: "app_cancel",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterviewCancelled,
		Outcome: applications.OutcomeInterviewCancelled, Verification: applications.VerificationEmailDetected,
		OccurredAt: t0.Add(time.Hour), DedupeKey: "email_signal:conn-cancel:msg-cancel:detected",
		MailboxConnectionID: "conn-cancel", MailboxMessageID: "msg-cancel",
	})
	require.True(t, res.Recorded)
	require.Nil(t, res.State.FirstInterviewAt)
	milestones := milestoneByOutcome(t, store, "cand_cancel", "app_cancel")
	require.Equal(t, applications.MilestoneStatusCancelled, milestones["interview"].Status)
	require.False(t, milestones["interview"].Counted)
	require.NotNil(t, milestones["interview"].CancelledAt)
	metrics, err := store.Metrics(ctx, t0.Add(-time.Hour), t0.Add(24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, int64(0), metrics.Funnel.Interview)

	res = record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_cancel", ApplicationID: "app_cancel",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailConfirmed,
		OccurredAt: t0.Add(2 * time.Hour), DedupeKey: "email_signal:conn-cancel:msg-resched:confirmed",
		MailboxConnectionID: "conn-cancel", MailboxMessageID: "msg-resched",
	})
	require.NotNil(t, res.State.FirstInterviewAt)
	milestones = milestoneByOutcome(t, store, "cand_cancel", "app_cancel")
	require.Equal(t, applications.MilestoneStatusActive, milestones["interview"].Status)
	require.True(t, milestones["interview"].Counted)
	require.Equal(t, string(applications.VerificationCorroborated), milestones["interview"].FusedVerification)
	metrics, err = store.Metrics(ctx, t0.Add(-time.Hour), t0.Add(24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, int64(1), metrics.Funnel.Interview)

	// ATS retraction appends a correction, recomputes the milestone from
	// remaining evidence, and never lets a weaker level survive without it.
	atsKey := "ats:stawi_hire:conn-ret:evt-ret"
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_retract", ApplicationID: "app_retract",
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-ret:1",
		Provider: "stawi_hire", ConnectionID: "conn-ret", ExternalEventID: "evt-ret",
	})
	record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_retract", ApplicationID: "app_retract",
		Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailDetected,
		OccurredAt: t0.Add(time.Hour), DedupeKey: "email_signal:conn-ret:msg-ret:detected",
		MailboxConnectionID: "conn-ret", MailboxMessageID: "msg-ret",
	})
	state, err := store.GetState(ctx, "app_retract")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationCorroborated, state.Verification)

	retract := applications.OutcomeEventInput{
		CandidateID: "cand_retract", ApplicationID: "app_retract",
		EventType: applications.OutcomeEventCorrection, Source: applications.SourceStawiHire,
		Verification: applications.VerificationATSReported, Actor: applications.ActorSystem,
		OccurredAt: t0.Add(2 * time.Hour), DedupeKey: "retract:ats:evt-ret",
		RetractsEvidenceKey: atsKey,
	}
	res = record(t, store, retract)
	require.True(t, res.Recorded)
	require.Equal(t, applications.OutcomeInterview, res.State.CurrentOutcome)
	require.Equal(t, applications.VerificationEmailDetected, res.State.Verification)
	milestones = milestoneByOutcome(t, store, "cand_retract", "app_retract")
	require.Equal(t, string(applications.VerificationEmailDetected), milestones["interview"].FusedVerification)
	evidence, err := store.ListEvidenceByApplication(ctx, "cand_retract", "app_retract")
	require.NoError(t, err)
	for _, ev := range evidence {
		if ev.EvidenceKey == atsKey {
			require.Equal(t, applications.EvidenceStatusRetracted, ev.Status)
		}
	}
	// Replaying the retraction is idempotent.
	res = record(t, store, retract)
	require.False(t, res.Recorded)
	n, err := store.CountEvents(ctx, "app_retract")
	require.NoError(t, err)
	require.Equal(t, 3, n)

	// Retracting the final email evidence recomputes the milestone as
	// retracted with the lowest non-empty fused level and no current outcome.
	res = record(t, store, applications.OutcomeEventInput{
		CandidateID: "cand_retract", ApplicationID: "app_retract",
		EventType: applications.OutcomeEventCorrection, Source: applications.SourceExternal,
		Verification: applications.VerificationEmailConfirmed, Actor: applications.ActorSystem,
		OccurredAt: t0.Add(3 * time.Hour), DedupeKey: "retract:email:msg-ret",
		RetractsEventID: "msg-ret",
	})
	require.True(t, res.Recorded)
	require.Empty(t, res.State.CurrentOutcome)
	milestones = milestoneByOutcome(t, store, "cand_retract", "app_retract")
	require.Equal(t, applications.MilestoneStatusRetracted, milestones["interview"].Status)
	require.False(t, milestones["interview"].Counted)
	require.Equal(t, string(applications.VerificationCandidateReported), milestones["interview"].FusedVerification)
}

func TestOutcomeStoreConcurrentATSEmailFusionNoLostEvidence(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	store := applications.NewOutcomeStore(db)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	inputs := []applications.OutcomeEventInput{
		{
			CandidateID: "cand_race", ApplicationID: "app_race",
			Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
			Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
			Actor: applications.ActorSystem, OccurredAt: t0, DedupeKey: "ats_stage:evt-race:1",
			Provider: "stawi_hire", ConnectionID: "conn-race", ExternalEventID: "evt-race",
		},
		{
			CandidateID: "cand_race", ApplicationID: "app_race",
			Source: applications.SourceExternal, EventType: applications.OutcomeEventInterview,
			Outcome: applications.OutcomeInterview, Verification: applications.VerificationEmailDetected,
			Actor: applications.ActorSystem, OccurredAt: t0.Add(time.Hour),
			DedupeKey:           "email_signal:conn-race:msg-race:detected",
			MailboxConnectionID: "conn-race", MailboxMessageID: "msg-race",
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
		require.True(t, ok, "each independent source event is recorded")
	}
	n, err := store.CountEvents(ctx, "app_race")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	evidence, err := store.ListEvidenceByApplication(ctx, "cand_race", "app_race")
	require.NoError(t, err)
	require.Len(t, evidence, 2)
	state, err := store.GetState(ctx, "app_race")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationCorroborated, state.Verification)
	require.False(t, state.Disputed)
}

func TestOutcomeFusionBackfillMigrationBuildsMilestonesAndEvidence(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	// Simulate pre-fusion ledger rows written before the milestone and
	// evidence tables existed.
	for _, ev := range []struct {
		eventID, dedupe, eventType, outcome, verification, source string
		occurred                                                  time.Time
	}{
		{"ev_ats", "ats:interview", "employer_milestone", "interview", "ats_reported", "stawi_hire", t0},
		{"ev_email", "email_signal:conn:msg:detected", "interview_recorded", "interview", "email_detected", "external", t0.Add(time.Hour)},
	} {
		_, err := db.ExecContext(ctx, `
INSERT INTO application_outcome_events
  (event_id, dedupe_key, candidate_id, application_id, event_type, outcome, verification,
   source, actor, occurred_at, recorded_at, data)
VALUES ($1,$2,'cand_mig','app_mig',$3,$4,$5,$6,'system',$7,$7,'{}'::jsonb)`,
			ev.eventID, ev.dedupe, ev.eventType, ev.outcome, ev.verification, ev.source, ev.occurred)
		require.NoError(t, err)
	}
	_, err := db.ExecContext(ctx, `
INSERT INTO application_outcome_states
  (application_id, candidate_id, source, current_outcome, verification, applied_at,
   last_event_id, last_event_at, created_at, updated_at)
VALUES ('app_mig','cand_mig','external','interview','ats_reported',$1,'ev_email',$2,$2,$2)`,
		t0, t0.Add(time.Hour))
	require.NoError(t, err)

	body, err := os.ReadFile(filepath.Join("..", "..", "apps", "matching", "migrations", "0001", "20270102_0039_outcome_evidence_fusion.sql"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(body))
	require.NoError(t, err)
	// Re-running the backfill is idempotent.
	_, err = db.ExecContext(ctx, string(body))
	require.NoError(t, err)

	store := applications.NewOutcomeStore(db)
	milestones, err := store.ListMilestonesByApplication(ctx, "cand_mig", "app_mig")
	require.NoError(t, err)
	require.Len(t, milestones, 1)
	require.Equal(t, "interview", milestones[0].Outcome)
	require.Equal(t, string(applications.VerificationCorroborated), milestones[0].FusedVerification)
	evidence, err := store.ListEvidenceByApplication(ctx, "cand_mig", "app_mig")
	require.NoError(t, err)
	require.Len(t, evidence, 2)
	state, err := store.GetState(ctx, "app_mig")
	require.NoError(t, err)
	require.Equal(t, applications.VerificationCorroborated, state.Verification)
}
