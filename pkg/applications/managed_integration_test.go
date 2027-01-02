//go:build integration

package applications_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type managedSeed struct {
	id, profileID, name  string
	planID, subscription string
	periodEnd            *time.Time
	createdAt            time.Time
	checkoutAt           *time.Time
}

func seedCandidate(t *testing.T, db *sql.DB, s managedSeed) {
	t.Helper()
	if s.createdAt.IsZero() {
		s.createdAt = time.Now().UTC()
	}
	_, err := db.Exec(`
INSERT INTO candidate_profiles
  (id, profile_id, name, plan_id, subscription, current_period_end, cancel_at_period_end, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, false, $7, $7)`,
		s.id, s.profileID, s.name, s.planID, s.subscription, s.periodEnd, s.createdAt)
	require.NoError(t, err)
	if s.checkoutAt != nil {
		_, err = db.Exec(`
INSERT INTO candidate_checkouts
  (prompt_id, candidate_id, plan_id, status, activated_at, paid_at, created_at, updated_at)
VALUES ($1, $2, $3, 'paid', $4, $4, $4, $4)`,
			"chk_"+s.id, s.id, s.planID, *s.checkoutAt)
		require.NoError(t, err)
		if s.subscription == "paid" {
			_, err = db.Exec(`UPDATE candidate_profiles SET subscription_id = $2 WHERE id = $1`, s.id, "chk_"+s.id)
			require.NoError(t, err)
		}
	}
}

func TestManagedWorkbenchQueueFiltersAndSLA(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	now := time.Now().UTC()
	future := now.Add(15 * 24 * time.Hour)
	past := now.Add(-time.Hour)
	started := now.Add(-30 * time.Hour)

	seedCandidate(t, db, managedSeed{id: "cand_managed", profileID: "prof_managed", name: "Amina", planID: "managed", subscription: "paid", periodEnd: &future, checkoutAt: &started})
	seedCandidate(t, db, managedSeed{id: "cand_starter", profileID: "prof_starter", planID: "starter", subscription: "paid", periodEnd: &future})
	seedCandidate(t, db, managedSeed{id: "cand_paused", profileID: "prof_paused", planID: "managed", subscription: "past_due", periodEnd: &future})
	seedCandidate(t, db, managedSeed{id: "cand_cancelled", profileID: "prof_cancelled", planID: "managed", subscription: "cancelled", periodEnd: &future})
	seedCandidate(t, db, managedSeed{id: "cand_expired", profileID: "prof_expired", planID: "managed", subscription: "paid", periodEnd: &past})
	seedCandidate(t, db, managedSeed{id: "cand_legacy", profileID: "prof_legacy", name: "Legacy", planID: "pro", subscription: "paid", periodEnd: &future, createdAt: now.Add(-2 * time.Hour)})

	store := applications.NewManagedStore(db, applications.NewOutcomeStore(db))
	res, err := store.ListQueue(ctx, applications.ManagedQueueParams{})
	require.NoError(t, err)
	require.Equal(t, applications.ManagedQueueNeedsFulfilment, res.Filter)
	require.Len(t, res.Items, 2, "only active Managed/pro subscribers belong in the queue")

	byID := map[string]applications.ManagedSubscriber{}
	for _, it := range res.Items {
		byID[it.CandidateID] = it
	}
	managed, ok := byID["prof_managed"]
	require.True(t, ok, "candidate key is the profile id")
	require.Equal(t, "Amina", managed.DisplayName)
	require.Equal(t, "managed", managed.Plan.ID)
	require.Equal(t, "paid", managed.Plan.Status)
	require.Equal(t, applications.ManagedQueueNeedsFulfilment, managed.Status)
	require.True(t, managed.SLAOverdue)
	require.InDelta(t, float64((30 * time.Hour).Seconds()), float64(managed.SLAAgeSeconds), 120)
	require.Equal(t, int64((applications.ManagedSLATarget).Seconds()), managed.SLATargetSeconds)
	require.Zero(t, managed.ApplicationProgress.Total)

	legacy, ok := byID["prof_legacy"]
	require.True(t, ok)
	require.Equal(t, "pro", legacy.Plan.ID)
	require.False(t, legacy.SLAOverdue)
	require.InDelta(t, float64((2 * time.Hour).Seconds()), float64(legacy.SLAAgeSeconds), 120)

	fulfilled, err := store.ListQueue(ctx, applications.ManagedQueueParams{Status: applications.ManagedQueueFulfilled})
	require.NoError(t, err)
	require.Empty(t, fulfilled.Items)

	all, err := store.ListQueue(ctx, applications.ManagedQueueParams{Status: applications.ManagedQueueAll, Limit: 1})
	require.NoError(t, err)
	require.Len(t, all.Items, 1)
	require.True(t, all.HasMore)

	_, err = store.ListQueue(ctx, applications.ManagedQueueParams{Status: "bogus"})
	require.ErrorIs(t, err, applications.ErrInvalidManagedQueue)
	_, err = store.ListQueue(ctx, applications.ManagedQueueParams{Offset: -1})
	require.ErrorIs(t, err, applications.ErrInvalidManagedQueue)
}

func TestManagedWorkbenchRecordsStaffApplicationIdempotentlyWithActorAndOutcome(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	now := time.Now().UTC()
	future := now.Add(15 * 24 * time.Hour)
	started := now.Add(-2 * time.Hour)
	seedCandidate(t, db, managedSeed{id: "cand_1", profileID: "prof_1", name: "Amina", planID: "managed", subscription: "paid", periodEnd: &future, checkoutAt: &started})
	seedCandidate(t, db, managedSeed{id: "cand_2", profileID: "prof_2", planID: "starter", subscription: "paid", periodEnd: &future})

	outcomes := applications.NewOutcomeStore(db)
	store := applications.NewManagedStore(db, outcomes)
	eventLog := applications.NewEventLog(db)
	appStore := applications.NewStore(db)

	in := applications.StaffApplicationInput{
		CandidateKey: "prof_1", ActorID: "staff_1", IdempotencyKey: "idem-1",
		OpportunityID: "opp_1", JobTitle: "Cook", EmployerName: "Kitchen",
		JobURL: "https://example.test/job/1", JobSource: "LinkedIn", Channel: applications.ChannelOnline,
	}
	res, err := store.RecordStaffApplication(ctx, in)
	require.NoError(t, err)
	require.True(t, res.Created)
	require.NotEmpty(t, res.ApplicationID)
	require.Equal(t, "prof_1", res.CandidateID)
	require.Equal(t, "staff", res.RecordedBy.Type)
	require.Equal(t, "staff_1", res.RecordedBy.ID)

	app, err := appStore.GetByID(ctx, res.ApplicationID)
	require.NoError(t, err)
	require.Equal(t, "prof_1", app.CandidateID)
	require.Equal(t, applications.StatusSubmitted, app.Status)
	require.Equal(t, applications.SeekerApplied, applications.SeekerStage(app.SeekerStage))
	require.Equal(t, true, app.Metadata["managed"])
	require.Equal(t, "managed_staff", app.Metadata["method"])
	require.NotNil(t, app.SubmittedAt)

	// Explicit staff actor record (admin-only, not in candidate-facing data).
	var actorType, actorID string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT actor_type, actor_id FROM managed_app_records WHERE application_id = $1`, res.ApplicationID).
		Scan(&actorType, &actorID))
	require.Equal(t, "staff", actorType)
	require.Equal(t, "staff_1", actorID)

	// Application timeline event records actor staff without leaking the
	// internal staff profile id into candidate-visible event data.
	events, err := eventLog.ListByApplication(ctx, res.ApplicationID, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, applications.ActorStaff, events[0].Actor)
	require.Equal(t, applications.EventKindCreated, events[0].Kind)
	require.Equal(t, "staff", events[0].Data["actor_type"])
	require.NotContains(t, events[0].Data, "staff_id")
	require.NotContains(t, events[0].Data, "actor_id")

	// Outcome ledger tracks the staff-recorded application like any other.
	ledger, err := outcomes.ListEventsByCandidate(ctx, "prof_1", 10)
	require.NoError(t, err)
	require.Len(t, ledger, 1)
	require.Equal(t, string(applications.OutcomeApplied), ledger[0].Outcome)
	require.Equal(t, string(applications.VerificationCandidateReported), ledger[0].Verification)
	require.Equal(t, string(applications.ActorStaff), ledger[0].Actor)
	require.Equal(t, "applied:"+res.ApplicationID, ledger[0].DedupeKey)
	state, err := outcomes.GetState(ctx, res.ApplicationID)
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeApplied, state.CurrentOutcome)
	require.Equal(t, applications.VerificationCandidateReported, state.Verification)

	// Idempotent replay by idempotency key.
	again, err := store.RecordStaffApplication(ctx, in)
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Equal(t, res.ApplicationID, again.ApplicationID)
	require.Equal(t, "staff_1", again.RecordedBy.ID)

	// Idempotent for the same candidate/opportunity even with another key.
	second := in
	second.IdempotencyKey = "idem-2"
	samePair, err := store.RecordStaffApplication(ctx, second)
	require.NoError(t, err)
	require.False(t, samePair.Created)
	require.Equal(t, res.ApplicationID, samePair.ApplicationID)

	var appCount, recordCount int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM applications WHERE candidate_id = 'prof_1'`).Scan(&appCount))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM managed_app_records WHERE candidate_id = 'prof_1'`).Scan(&recordCount))
	require.Equal(t, 1, appCount)
	require.Equal(t, 1, recordCount)

	// Queue now shows the subscriber as fulfilled.
	fulfilled, err := store.ListQueue(ctx, applications.ManagedQueueParams{Status: applications.ManagedQueueFulfilled})
	require.NoError(t, err)
	require.Len(t, fulfilled.Items, 1)
	require.Equal(t, "prof_1", fulfilled.Items[0].CandidateID)
	require.Equal(t, applications.ManagedQueueFulfilled, fulfilled.Items[0].Status)
	require.Equal(t, 1, fulfilled.Items[0].ApplicationProgress.StaffRecorded)
	require.Equal(t, 1, fulfilled.Items[0].ApplicationProgress.Total)
	needQueue, err := store.ListQueue(ctx, applications.ManagedQueueParams{Status: applications.ManagedQueueNeedsFulfilment})
	require.NoError(t, err)
	require.Empty(t, needQueue.Items)

	// Reject recording for a non-Managed candidate; missing candidate -> not found.
	_, err = store.RecordStaffApplication(ctx, applications.StaffApplicationInput{
		CandidateKey: "prof_2", ActorID: "staff_1", JobTitle: "Cook",
	})
	require.ErrorIs(t, err, applications.ErrNotManaged)
	_, err = store.RecordStaffApplication(ctx, applications.StaffApplicationInput{
		CandidateKey: "missing", ActorID: "staff_1", JobTitle: "Cook",
	})
	require.ErrorIs(t, err, applications.ErrNotFound)
}

func TestManagedWorkbenchConcurrentDuplicateRecordSingleApplication(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	now := time.Now().UTC()
	future := now.Add(15 * 24 * time.Hour)
	seedCandidate(t, db, managedSeed{id: "cand_c", profileID: "prof_c", planID: "managed", subscription: "paid", periodEnd: &future})

	store := applications.NewManagedStore(db, applications.NewOutcomeStore(db))
	const n = 6
	var wg sync.WaitGroup
	results := make([]applications.StaffApplicationResult, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = store.RecordStaffApplication(ctx, applications.StaffApplicationInput{
				CandidateKey: "prof_c", ActorID: fmt.Sprintf("staff_%d", i),
				IdempotencyKey: "same-key", JobTitle: "Driver",
			})
		}(i)
	}
	wg.Wait()
	var created int
	var appID string
	for i := 0; i < n; i++ {
		require.NoError(t, errs[i])
		appID = results[i].ApplicationID
		if results[i].Created {
			created++
		}
		require.Equal(t, results[0].ApplicationID, results[i].ApplicationID)
	}
	require.Equal(t, 1, created, "concurrent identical recordings create once")
	require.NotEmpty(t, appID)
	var apps, records, events int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM applications WHERE candidate_id = 'prof_c'`).Scan(&apps))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM managed_app_records WHERE application_id = $1`, appID).Scan(&records))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM application_events WHERE application_id = $1`, appID).Scan(&events))
	require.Equal(t, 1, apps)
	require.Equal(t, 1, records)
	require.Equal(t, 1, events)
}

func TestManagedWorkbenchRecordsStaffOutcomeThroughLedger(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	now := time.Now().UTC()
	future := now.Add(15 * 24 * time.Hour)
	seedCandidate(t, db, managedSeed{id: "cand_o", profileID: "prof_o", planID: "managed", subscription: "paid", periodEnd: &future})
	seedCandidate(t, db, managedSeed{id: "cand_other", profileID: "prof_other", planID: "managed", subscription: "paid", periodEnd: &future})

	outcomes := applications.NewOutcomeStore(db)
	store := applications.NewManagedStore(db, outcomes)
	appStore := applications.NewStore(db)

	created, err := store.RecordStaffApplication(ctx, applications.StaffApplicationInput{
		CandidateKey: "prof_o", ActorID: "staff_9", JobTitle: "Nurse",
	})
	require.NoError(t, err)

	occ := now.Add(time.Hour)
	out, err := store.RecordStaffOutcome(ctx, applications.StaffOutcomeInput{
		CandidateKey: "prof_o", ApplicationID: created.ApplicationID, ActorID: "staff_9",
		Stage: applications.SeekerInterview, OccurredAt: &occ, IdempotencyKey: "out-1",
	})
	require.NoError(t, err)
	require.Equal(t, string(applications.SeekerInterview), out.Stage)
	require.Equal(t, string(applications.OutcomeInterview), out.Outcome)
	require.Equal(t, string(applications.VerificationCandidateReported), out.Verification)
	require.Equal(t, "staff", out.RecordedBy.Type)
	require.Equal(t, "staff_9", out.RecordedBy.ID)
	require.True(t, out.Recorded)

	app, err := appStore.GetByID(ctx, created.ApplicationID)
	require.NoError(t, err)
	require.Equal(t, string(applications.SeekerInterview), app.SeekerStage)

	state, err := outcomes.GetState(ctx, created.ApplicationID)
	require.NoError(t, err)
	require.Equal(t, applications.OutcomeInterview, state.CurrentOutcome)
	require.Equal(t, applications.VerificationCandidateReported, state.Verification)
	require.NotNil(t, state.FirstInterviewAt)

	ledger, err := outcomes.ListEventsByCandidate(ctx, "prof_o", 20)
	require.NoError(t, err)
	require.Len(t, ledger, 2, "applied + interview")
	var interviewEvent *applications.OutcomeEventRecord
	for i := range ledger {
		if ledger[i].Outcome == string(applications.OutcomeInterview) {
			interviewEvent = &ledger[i]
		}
	}
	require.NotNil(t, interviewEvent)
	require.Equal(t, string(applications.ActorStaff), interviewEvent.Actor)
	require.Equal(t, "managed_outcome:"+created.ApplicationID+":out-1", interviewEvent.DedupeKey)
	require.NotContains(t, interviewEvent.Data, []byte("staff_9"))

	// Replay with the same idempotency key records nothing new.
	again, err := store.RecordStaffOutcome(ctx, applications.StaffOutcomeInput{
		CandidateKey: "prof_o", ApplicationID: created.ApplicationID, ActorID: "staff_9",
		Stage: applications.SeekerInterview, OccurredAt: &occ, IdempotencyKey: "out-1",
	})
	require.NoError(t, err)
	require.False(t, again.Recorded)
	require.Equal(t, 2, mustCount(t, db, `SELECT count(*) FROM application_outcome_events WHERE application_id = $1`, created.ApplicationID))

	// Another subscriber's application is not reachable through this candidate.
	_, err = store.RecordStaffOutcome(ctx, applications.StaffOutcomeInput{
		CandidateKey: "prof_other", ApplicationID: created.ApplicationID, ActorID: "staff_9",
		Stage: applications.SeekerOffer,
	})
	require.ErrorIs(t, err, applications.ErrNotFound)

	// Non-Managed subscriber is refused.
	_, err = store.RecordStaffOutcome(ctx, applications.StaffOutcomeInput{
		CandidateKey: "prof_missing", ApplicationID: created.ApplicationID, ActorID: "staff_9",
		Stage: applications.SeekerOffer,
	})
	require.ErrorIs(t, err, applications.ErrNotFound)
}

func mustCount(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(context.Background(), q, args...).Scan(&n))
	return n
}
