//go:build integration

package reminders_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/reminders"
)

type releaseCall struct {
	CandidateID   string
	OpportunityID string
	Status        string
	Reason        string
}

type recordingRelease struct {
	calls []releaseCall
}

func (r *recordingRelease) ReleasePendingForOpportunity(_ context.Context, candidateID, opportunityID, status, reason string) error {
	r.calls = append(r.calls, releaseCall{candidateID, opportunityID, status, reason})
	return nil
}

func seedOpportunity(t *testing.T, ctx context.Context, db *sql.DB, id, status string, hidden bool, hiddenReason string, deadline *time.Time) {
	t.Helper()
	var reason any
	if hiddenReason != "" {
		reason = hiddenReason
	}
	_, err := db.ExecContext(ctx, `
INSERT INTO opportunities
  (canonical_id, slug, kind, title, apply_url, status, hidden, hidden_reason, deadline, issuing_entity)
VALUES ($1::varchar(20), $1::text, 'job', $2::text, 'https://example.test/' || $1::text, $3::text, $4::bool, $5::text, $6::timestamptz, $7::text)`,
		id, "Role "+id, status, hidden, reason, deadline, "Employer "+id)
	require.NoError(t, err)
}

func (f *fixture) seedTracked(t *testing.T, id, candidate, opp, source string, stage applications.SeekerStage, confirmed bool) *applications.Application {
	t.Helper()
	now := time.Now().UTC()
	status := applications.StatusSubmitted
	var confirmedAt, submittedAt *time.Time
	if confirmed {
		confirmedAt, submittedAt = &now, &now
	} else {
		status = applications.StatusNew
	}
	app, err := f.apps.Create(f.ctx, applications.Application{
		ApplicationID: id, CandidateID: candidate, OpportunityID: opp, MatchID: "m_" + id,
		Status: status, CurrentStage: "applied", SeekerStage: string(stage),
		Source: source, JobTitle: "Role " + id, EmployerName: "Employer " + candidate,
		SubmissionConfirmedAt: confirmedAt, SubmittedAt: submittedAt, Metadata: map[string]any{"method": "test"},
	})
	require.NoError(t, err)
	return app
}

func TestClosureSweep_ClosesActiveAppsOnceAndSuppressesTerminal(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	past := time.Now().UTC().Add(-2 * time.Hour)
	seedOpportunity(t, f.ctx, f.db, "opp_closed", "closed", false, "", nil)
	seedOpportunity(t, f.ctx, f.db, "opp_expired", "active", false, "", &past)
	seedOpportunity(t, f.ctx, f.db, "opp_ended", "active", true, "employer closed the job", nil)
	seedOpportunity(t, f.ctx, f.db, "opp_withdrawn", "withdrawn", false, "", nil)
	seedOpportunity(t, f.ctx, f.db, "opp_open", "active", false, "", nil)
	seedOpportunity(t, f.ctx, f.db, "job_hire_1", "closed", false, "", nil)

	f.seedTracked(t, "app_closed", "c1", "opp_closed", "external", applications.SeekerApplied, true)
	f.seedTracked(t, "app_expired", "c2", "opp_expired", "external", applications.SeekerApplied, true)
	f.seedTracked(t, "app_ended", "c3", "opp_ended", "external", applications.SeekerApplied, true)
	f.seedTracked(t, "app_withdrawn", "c4", "opp_withdrawn", "external", applications.SeekerApplied, true)
	f.seedTracked(t, "app_open", "c5", "opp_open", "external", applications.SeekerApplied, true)
	f.seedTracked(t, "app_missing", "c6", "external:no-opportunity", "external", applications.SeekerApplied, true)
	terminal := f.seedTracked(t, "app_terminal", "c7", "opp_closed", "external", applications.SeekerApplied, true)
	rejected := applications.StatusRejected
	_, err := f.apps.ApplyTransition(f.ctx, terminal.ApplicationID, applications.Patch{Status: &rejected})
	require.NoError(t, err)
	f.seedTracked(t, "app_hire", "c8", "stawi_hire:job_hire_1", "stawi_hire", applications.SeekerApplied, true)
	f.seedTracked(t, "app_unconfirmed", "c9", "opp_closed", "external", "", false)

	// Reminders + scheduled deliveries that the sweep must cancel/suppress.
	soon := time.Now().UTC().Add(2 * time.Hour)
	_, err = f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_closed", ApplicationID: "app_closed", DueAt: soon,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
	})
	require.NoError(t, err)
	iv, err := f.interviews.Create(f.ctx, applications.Interview{
		InterviewID: "iv_ended", ApplicationID: "app_ended", StageType: "screening",
		ScheduledAt: &soon, Timezone: "UTC", Status: "scheduled",
	})
	require.NoError(t, err)
	_, err = f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_ended", ApplicationID: "app_ended", DueAt: soon,
		Status: applications.ReminderPending, Kind: applications.ReminderKindInterview, InterviewID: iv.InterviewID,
	})
	require.NoError(t, err)
	insertedNotice, err := f.outbox.Enqueue(f.ctx, applications.OutboxItem{
		ApplicationID: "app_closed", Kind: applications.OutboxKindInterviewInvite,
		DedupeKey: "interview_invite:app_closed:test", Payload: []byte(`{"signal_id":"sig_closed"}`),
		Status: applications.OutboxStatusPending,
	})
	require.NoError(t, err)
	require.True(t, insertedNotice)

	release := &recordingRelease{}
	outcomes := applications.NewOutcomeStore(f.db)
	sweep := &reminders.ClosureSweep{DB: f.db, Outbox: f.outbox, Outcomes: outcomes, Release: release, Batch: 50, Now: func() time.Time { return time.Now().UTC() }}
	sum, err := sweep.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 5, sum.Closed)
	require.Equal(t, 2, sum.RemindersCancelled)
	require.Equal(t, 3, sum.Suppressed)
	require.Equal(t, 5, sum.Notifications)
	require.Len(t, release.calls, 5)
	for _, c := range release.calls {
		require.Equal(t, matching.RecommendationExpired, c.Status)
		require.Equal(t, "job_closed", c.Reason)
	}

	reasons := map[string]string{
		"app_closed": "opportunity_closed", "app_expired": "deadline_passed",
		"app_ended": "listing_ended", "app_withdrawn": "opportunity_withdrawn",
		"app_hire": "opportunity_closed",
	}
	for appID, wantReason := range reasons {
		app, err := f.apps.GetByID(f.ctx, appID)
		require.NoError(t, err)
		require.Equal(t, true, app.Metadata["job_closed"], appID)
		require.Equal(t, wantReason, app.Metadata["job_closed_reason"], appID)
		require.Equal(t, "job_closed", app.Metadata["next_step"], appID)
		events, err := applications.NewEventLog(f.db).ListByApplication(f.ctx, appID, 50)
		require.NoError(t, err)
		closedEvents := 0
		for _, ev := range events {
			if ev.Kind == applications.EventKindJobClosed {
				closedEvents++
				require.Equal(t, wantReason, ev.Data["reason"])
				require.Equal(t, string(applications.ActorSystem), string(ev.Actor))
			}
		}
		require.Equal(t, 1, closedEvents, appID)
		state, stateErr := outcomes.GetState(f.ctx, appID)
		require.NoError(t, stateErr)
		require.NotNil(t, state.JobClosedAt, appID)
	}
	for _, untouched := range []string{"app_open", "app_missing", "app_terminal", "app_unconfirmed"} {
		app, err := f.apps.GetByID(f.ctx, untouched)
		require.NoError(t, err)
		require.NotEqual(t, true, app.Metadata["job_closed"], untouched)
		events, err := applications.NewEventLog(f.db).ListByApplication(f.ctx, untouched, 20)
		require.NoError(t, err)
		for _, ev := range events {
			require.NotEqual(t, applications.EventKindJobClosed, ev.Kind, untouched)
		}
	}

	// Pending reminders cancelled; their deliveries suppressed; one closure notice each.
	rem, err := f.reminders.Get(f.ctx, "rem_closed")
	require.NoError(t, err)
	require.Equal(t, applications.ReminderCancelled, rem.Status)
	require.Equal(t, "job_closed", rem.StopReason)
	rem2, err := f.reminders.Get(f.ctx, "rem_ended")
	require.NoError(t, err)
	require.Equal(t, applications.ReminderCancelled, rem2.Status)

	var jobClosedOutbox, pendingReminderOutbox, suppressedReminderOutbox, suppressedNoticeOutbox int
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_notification_outbox WHERE kind='job_closed' AND status='pending'`).Scan(&jobClosedOutbox))
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_notification_outbox WHERE kind IN ('reminder_due','interview_reminder') AND status='pending'`).Scan(&pendingReminderOutbox))
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_notification_outbox WHERE kind IN ('reminder_due','interview_reminder') AND status='suppressed' AND outcome='job_closed'`).Scan(&suppressedReminderOutbox))
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_notification_outbox WHERE kind='interview_invite' AND status='suppressed' AND outcome='job_closed'`).Scan(&suppressedNoticeOutbox))
	require.Equal(t, 5, jobClosedOutbox)
	require.Zero(t, pendingReminderOutbox)
	require.Equal(t, 2, suppressedReminderOutbox)
	require.Equal(t, 1, suppressedNoticeOutbox)

	// Idempotent: a second sweep changes nothing and adds no duplicates.
	sum, err = sweep.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Closed)
	require.Zero(t, sum.Notifications)
	require.Len(t, release.calls, 5)
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_notification_outbox WHERE kind='job_closed'`).Scan(&jobClosedOutbox))
	require.Equal(t, 5, jobClosedOutbox)
	var events int
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_events WHERE kind='job_closed'`).Scan(&events))
	require.Equal(t, 5, events)
	var outcomeEvents int
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_outcome_events WHERE event_type='job_closed'`).Scan(&outcomeEvents))
	require.Equal(t, 5, outcomeEvents)

	// Closure notifications deliver once through the outbox worker.
	w := f.worker()
	deliv, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 5, deliv.Sent)
	msgs := f.notify.take()
	require.Len(t, msgs, 5)
	for _, m := range msgs {
		require.Equal(t, notify.DefaultTemplateJobClosed, m.GetTemplate())
		payload := m.GetPayload().AsMap()
		require.Contains(t, payload["application_url"], "application=")
	}
	deliv, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, deliv.Sent)
	require.Empty(t, f.notify.take())
}

func TestClosureSweep_ConcurrentSweepsCloseOnce(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	seedOpportunity(t, f.ctx, f.db, "opp_conc_closed", "closed", false, "", nil)
	const apps = 12
	for i := 0; i < apps; i++ {
		id := "app_concurrent_" + string(rune('a'+i))
		f.seedTracked(t, id, "cand_"+id, "opp_conc_closed", "external", applications.SeekerApplied, true)
	}

	start := make(chan struct{})
	type result struct {
		sum reminders.ClosureSummary
		err error
	}
	results := make(chan result, 2)
	outcomes := applications.NewOutcomeStore(f.db)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			sweep := &reminders.ClosureSweep{DB: f.db, Outbox: f.outbox, Outcomes: outcomes, Batch: 50}
			sum, err := sweep.RunOnce(f.ctx)
			results <- result{sum: sum, err: err}
		}()
	}
	close(start)

	totalClosed := 0
	for i := 0; i < 2; i++ {
		r := <-results
		require.NoError(t, r.err)
		totalClosed += r.sum.Closed
	}
	require.Equal(t, apps, totalClosed, "each closed application is claimed by one sweep")
	var events, notifications, outcomeEvents int
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_events WHERE kind='job_closed'`).Scan(&events))
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_notification_outbox WHERE kind='job_closed'`).Scan(&notifications))
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM application_outcome_events WHERE event_type='job_closed'`).Scan(&outcomeEvents))
	require.Equal(t, apps, events)
	require.Equal(t, apps, notifications)
	require.Equal(t, apps, outcomeEvents)
}

func TestClosureSweep_ReleasesPendingRecommendationThroughMatchingStore(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	seedOpportunity(t, f.ctx, f.db, "opp_rec_closed", "closed", false, "", nil)
	f.seedTracked(t, "app_rec", "cand_rec", "opp_rec_closed", "external", applications.SeekerApplied, true)
	_, err := f.db.ExecContext(f.ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('cand_rec', 'cand_rec')`)
	require.NoError(t, err)
	_, err = f.db.ExecContext(f.ctx, `
INSERT INTO candidate_recommendations (id, candidate_id, opportunity_id, status)
VALUES ('rec_1', 'cand_rec', 'opp_rec_closed', 'pending')`)
	require.NoError(t, err)

	sweep := &reminders.ClosureSweep{DB: f.db, Outbox: f.outbox, Release: matching.NewStore(f.db), Batch: 10}
	sum, err := sweep.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Closed)

	var status, reason string
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT status, release_reason FROM candidate_recommendations WHERE id='rec_1'`).Scan(&status, &reason))
	require.Equal(t, matching.RecommendationExpired, status)
	require.Equal(t, "job_closed", reason)
}
