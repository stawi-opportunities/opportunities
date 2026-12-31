//go:build integration

package reminders_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/reminders"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type captureNotify struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu   sync.Mutex
	got  []*notificationv1.Notification
	fail bool
}

func (c *captureNotify) Send(_ context.Context, req *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return connect.NewError(connect.CodeUnavailable, "notification service unavailable")
	}
	c.got = append(c.got, req.GetData()...)
	return nil
}

func (c *captureNotify) take() []*notificationv1.Notification {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.got
	c.got = nil
	return out
}

func (c *captureNotify) setFail(v bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail = v
}

func notifyClient(t *testing.T) (*captureNotify, notificationv1connect.NotificationServiceClient) {
	t.Helper()
	capture := &captureNotify{}
	srv := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(srv, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	return capture, notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, hs.URL)))
}

type fixture struct {
	ctx        context.Context
	db         *sql.DB
	apps       *applications.Store
	reminders  *applications.RemindersStore
	interviews *applications.InterviewStore
	outbox     *applications.OutboxStore
	notify     *captureNotify
	client     notificationv1connect.NotificationServiceClient
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	capture, cli := notifyClient(t)
	return &fixture{
		ctx: ctx, db: db,
		apps: applications.NewStore(db), reminders: applications.NewRemindersStore(db),
		interviews: applications.NewInterviewStore(db), outbox: applications.NewOutboxStore(db),
		notify: capture, client: cli,
	}
}

func (f *fixture) worker() *reminders.Worker {
	return &reminders.Worker{
		Outbox: f.outbox, Applications: f.apps, Reminders: f.reminders, Interviews: f.interviews,
		Notify: f.client, Templates: notify.Templates{}, SiteURL: "https://site.test",
		Interval: time.Minute, Lease: 2 * time.Minute, Batch: 20, MaxAttempts: 3,
		RetryBase: time.Minute, RetryCap: time.Hour, Retention: 30 * 24 * time.Hour,
		Now: func() time.Time { return time.Now().UTC() },
	}
}

func (f *fixture) seedApp(t *testing.T, id, candidate, opp, title, employer string) *applications.Application {
	t.Helper()
	now := time.Now().UTC()
	app, err := f.apps.Create(f.ctx, applications.Application{
		ApplicationID: id, CandidateID: candidate, OpportunityID: opp, MatchID: "m_" + id,
		Status: applications.StatusSubmitted, CurrentStage: "applied", SeekerStage: string(applications.SeekerApplied),
		Source: string(applications.SourceExternal), JobTitle: title, EmployerName: employer,
		SubmissionConfirmedAt: &now, SubmittedAt: &now, Metadata: map[string]any{"method": "test"},
	})
	require.NoError(t, err)
	return app
}

func (f *fixture) optIn(t *testing.T, candidate string, followup, interview bool) {
	t.Helper()
	_, err := f.reminders.UpsertSettings(f.ctx, applications.ReminderSettingsRecord{
		CandidateID: candidate, FollowupOptIn: followup, InterviewOptIn: interview, FollowupDelayDays: 7,
	})
	require.NoError(t, err)
}

func outboxRow(t *testing.T, ctx context.Context, db *sql.DB, reminderID string) applications.OutboxItem {
	t.Helper()
	var id string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT id FROM application_notification_outbox WHERE reminder_id = $1 ORDER BY created_at DESC LIMIT 1`, reminderID).Scan(&id))
	item, err := applications.NewOutboxStore(db).Get(ctx, id)
	require.NoError(t, err)
	return *item
}

func TestWorker_DueReminderSendsOnceWithDeepLinkAndDedupe(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	f.seedApp(t, "app_due", "cand_due", "opp_due", "Operations Supervisor", "Acme Logistics")
	f.optIn(t, "cand_due", true, false)
	due := time.Now().UTC().Add(-time.Minute)
	rem, err := f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_due", ApplicationID: "app_due", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup, Note: "Follow up",
	})
	require.NoError(t, err)
	require.NotNil(t, rem)

	// Re-enqueueing the same due occurrence is idempotent.
	inserted, err := f.outbox.Enqueue(f.ctx, applications.OutboxItem{
		ApplicationID: "app_due", ReminderID: "rem_due", Kind: applications.OutboxKindReminderDue,
		DedupeKey: applications.ReminderDedupeKey("rem_due", due), NextAttemptAt: &due,
	})
	require.NoError(t, err)
	require.False(t, inserted, "duplicate dedupe key must not enqueue a second row")

	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Sent)
	require.Equal(t, 1, sum.Claimed)
	msgs := f.notify.take()
	require.Len(t, msgs, 1)
	require.Equal(t, notify.DefaultTemplateReminderDue, msgs[0].GetTemplate())
	payload := msgs[0].GetPayload().AsMap()
	require.Equal(t, "app_due", payload["application_id"])
	require.Equal(t, "rem_due", payload["reminder_id"])
	require.Equal(t, "Operations Supervisor", payload["job_title"])
	require.Equal(t, "Acme Logistics", payload["employer"])
	require.Contains(t, payload["application_url"], "/dashboard/?")
	require.Contains(t, payload["application_url"], "application=app_due")
	require.Contains(t, payload["application_url"], "reminder=rem_due")
	require.Contains(t, payload["application_url"], "#applications")
	row := outboxRow(t, f.ctx, f.db, "rem_due")
	require.Equal(t, applications.OutboxStatusSent, row.Status)
	require.Equal(t, "delivered", row.Outcome)
	got, err := f.reminders.Get(f.ctx, "rem_due")
	require.NoError(t, err)
	require.NotNil(t, got.LastNotifiedAt)

	// A second pass never re-sends the same due reminder.
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Sent)
	require.Empty(t, f.notify.take())
}

func TestWorker_OptOutAndReminderLifecycleSuppressDelivery(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	f.seedApp(t, "app_opt", "cand_opt", "opp_opt", "Driver", "Fleet Co")
	// Reminder settings default off.
	due := time.Now().UTC().Add(-time.Minute)
	_, err := f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_opt", ApplicationID: "app_opt", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
	})
	require.NoError(t, err)
	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Suppressed)
	require.Empty(t, f.notify.take())
	row := outboxRow(t, f.ctx, f.db, "rem_opt")
	require.Equal(t, applications.OutboxStatusSuppressed, row.Status)
	require.Equal(t, "opted_out", row.Outcome)

	// Done/dismissed/cancelled reminders suppress their pending outbox row.
	f.optIn(t, "cand_opt", true, false)
	_, err = f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_done", ApplicationID: "app_opt", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
	})
	require.NoError(t, err)
	done := applications.ReminderDone
	_, err = f.reminders.Update(f.ctx, "rem_done", applications.ReminderPatch{Status: &done})
	require.NoError(t, err)
	row = outboxRow(t, f.ctx, f.db, "rem_done")
	require.Equal(t, applications.OutboxStatusSuppressed, row.Status)
	require.Equal(t, "done", row.Outcome)

	// Snoozing supersedes the old occurrence and queues a future one.
	_, err = f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_snooze", ApplicationID: "app_opt", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
	})
	require.NoError(t, err)
	future := time.Now().UTC().Add(72 * time.Hour)
	_, err = f.reminders.Update(f.ctx, "rem_snooze", applications.ReminderPatch{DueAt: &future})
	require.NoError(t, err)
	var statuses []string
	rows, err := f.db.QueryContext(f.ctx, `SELECT status || ':' || outcome FROM application_notification_outbox WHERE reminder_id='rem_snooze' ORDER BY created_at, id`)
	require.NoError(t, err)
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		statuses = append(statuses, s)
	}
	require.NoError(t, rows.Close())
	require.Len(t, statuses, 2)
	require.Contains(t, statuses, "suppressed:superseded")
	// The future row is not due, so a pass sends nothing.
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Sent)
	require.Zero(t, sum.Claimed)
	require.Empty(t, f.notify.take())
}

func TestWorker_TerminalApplicationAndCancelledCompletedInterviewSuppress(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	f.seedApp(t, "app_terminal", "cand_term", "opp_term", "Cook", "Kitchen")
	f.optIn(t, "cand_term", true, true)
	due := time.Now().UTC().Add(-time.Minute)
	_, err := f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_term", ApplicationID: "app_terminal", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
	})
	require.NoError(t, err)
	hired := applications.SeekerHired
	_, err = f.apps.SetStageByID(f.ctx, "cand_term", "app_terminal", applications.StageUpdate{Stage: &hired})
	require.NoError(t, err)
	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Suppressed)
	require.Contains(t, outboxRow(t, f.ctx, f.db, "rem_term").Outcome, "application_terminal")
	require.Empty(t, f.notify.take())

	// Interview reminder is suppressed when the interview was cancelled or completed.
	f.seedApp(t, "app_iv", "cand_iv", "opp_iv", "Analyst", "Data Co")
	f.optIn(t, "cand_iv", false, true)
	scheduled := time.Now().UTC().Add(24 * time.Hour)
	iv, err := f.interviews.Create(f.ctx, applications.Interview{
		InterviewID: "iv1", ApplicationID: "app_iv", StageType: "technical",
		ScheduledAt: &scheduled, Timezone: "UTC", Status: "scheduled",
	})
	require.NoError(t, err)
	_, err = f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_iv", ApplicationID: "app_iv", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindInterview, InterviewID: iv.InterviewID,
	})
	require.NoError(t, err)
	iv.Status = "completed"
	_, err = f.interviews.Update(f.ctx, *iv)
	require.NoError(t, err)
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Suppressed)
	require.Equal(t, "interview_completed", outboxRow(t, f.ctx, f.db, "rem_iv").Outcome)
	require.Empty(t, f.notify.take())
}

func TestWorker_RetryBackoffAndMaxAttemptsNeverLoop(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	f.seedApp(t, "app_retry", "cand_retry", "opp_retry", "Driver", "Fleet Co")
	f.optIn(t, "cand_retry", true, false)
	due := time.Now().UTC().Add(-time.Minute)
	_, err := f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_retry", ApplicationID: "app_retry", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
	})
	require.NoError(t, err)
	f.notify.setFail(true)
	w := f.worker()
	w.MaxAttempts = 2
	w.RetryBase = 2 * time.Minute
	w.RetryCap = 10 * time.Minute

	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Failed)
	row := outboxRow(t, f.ctx, f.db, "rem_retry")
	require.Equal(t, applications.OutboxStatusPending, row.Status)
	require.Equal(t, 1, row.Attempts)
	require.NotEmpty(t, row.LastError)
	require.NotNil(t, row.NextAttemptAt)
	require.True(t, row.NextAttemptAt.After(time.Now().UTC()), "failed send must back off")

	// Not due again until next_attempt_at passes.
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Claimed)

	// Make it due and fail the second attempt: terminal failed, no further loop.
	_, err = f.db.ExecContext(f.ctx, `UPDATE application_notification_outbox SET next_attempt_at = now() - interval '1 second' WHERE reminder_id = 'rem_retry'`)
	require.NoError(t, err)
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Failed)
	row = outboxRow(t, f.ctx, f.db, "rem_retry")
	require.Equal(t, applications.OutboxStatusFailed, row.Status)
	require.Equal(t, "attempts_exhausted", row.Outcome)
	require.Equal(t, 2, row.Attempts)

	_, err = f.db.ExecContext(f.ctx, `UPDATE application_notification_outbox SET next_attempt_at = now() - interval '1 second' WHERE reminder_id = 'rem_retry'`)
	require.NoError(t, err)
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Claimed)
	require.Zero(t, sum.Failed)
	require.Empty(t, f.notify.take())
}

func TestWorker_QuietHoursDeferAndDisabledNotificationGraceful(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	f.seedApp(t, "app_quiet", "cand_quiet", "opp_quiet", "Nurse", "Clinic")
	f.optIn(t, "cand_quiet", true, false)
	due := time.Now().UTC().Add(-time.Minute)
	_, err := f.reminders.Create(f.ctx, applications.Reminder{
		ReminderID: "rem_quiet", ApplicationID: "app_quiet", DueAt: due,
		Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
	})
	require.NoError(t, err)

	w := f.worker()
	now := time.Now().UTC()
	// Put local time inside quiet hours regardless of the current hour.
	loc := time.FixedZone("TEST", 0)
	local := now.In(loc)
	w.Now = func() time.Time { return time.Date(local.Year(), local.Month(), local.Day(), 23, 0, 0, 0, time.UTC) }
	w.QuietLocation = time.UTC
	w.QuietEndHour = 8
	w.QuietStartHour = 20
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Deferred)
	require.Empty(t, f.notify.take())
	row := outboxRow(t, f.ctx, f.db, "rem_quiet")
	require.Equal(t, applications.OutboxStatusPending, row.Status)
	require.Equal(t, 0, row.Attempts, "quiet-hours deferral is not a failed attempt")
	require.NotNil(t, row.NextAttemptAt)

	// Disabled notification client is a graceful no-op: row stays pending.
	disabled := f.worker()
	disabled.Notify = nil
	sum, err = disabled.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Claimed)
	require.Equal(t, applications.OutboxStatusPending, outboxRow(t, f.ctx, f.db, "rem_quiet").Status)
}
