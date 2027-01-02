//go:build integration

package reminders_test

import (
	"context"
	"database/sql"
	"encoding/json"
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
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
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
	signals    *emailinsight.Store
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
		interviews: applications.NewInterviewStore(db), signals: emailinsight.NewStore(db),
		outbox: applications.NewOutboxStore(db), notify: capture, client: cli,
	}
}

func (f *fixture) worker() *reminders.Worker {
	return &reminders.Worker{
		Outbox: f.outbox, Applications: f.apps, Reminders: f.reminders, Interviews: f.interviews,
		Signals: f.signals, Notify: f.client, Templates: notify.Templates{}, SiteURL: "https://site.test",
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

func (f *fixture) addWatch(t *testing.T, candidateID, connectionID, status string) {
	t.Helper()
	err := f.signals.UpsertWatch(f.ctx, &emailinsight.MailboxWatch{
		ID: "watch_" + candidateID + "_" + connectionID, CandidateID: candidateID,
		ConnectionID: connectionID, Provider: "imap", Address: candidateID + "@example.test",
		Status: status, NextPollAt: time.Now().UTC().Add(time.Hour),
	})
	require.NoError(t, err)
}

func (f *fixture) addInterviewSignal(t *testing.T, candidateID, appID, signalID string, opts ...func(*emailinsight.Signal)) {
	t.Helper()
	now := time.Now().UTC()
	sig := &emailinsight.Signal{
		ID: signalID, CandidateID: candidateID, ConnectionID: "conn-" + candidateID,
		MailboxMessageID: "msg-" + signalID, ThreadID: "thread-" + signalID,
		ApplicationID: appID, SignalKind: emailinsight.KindInterviewInvite, Confidence: 0.72,
		StageSuggestion: "interview", Employer: "Acme Ltd", Role: "Backend Engineer",
		Sender: "secret-sender@acme.test", SenderDomain: "acme.test", SenderVerified: true,
		Excerpt: "SECRET_EXCERPT_MARKER", Status: emailinsight.SignalStatusSuggested,
		ReceivedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	for _, opt := range opts {
		opt(sig)
	}
	inserted, err := f.signals.InsertSignal(f.ctx, sig)
	require.NoError(t, err)
	require.True(t, inserted)
}

func (f *fixture) enqueueInterviewNotice(t *testing.T, candidateID, appID, signalID string, eventTime *time.Time, threadID string) applications.OutboxItem {
	t.Helper()
	now := time.Now().UTC()
	payload, err := json.Marshal(map[string]any{"application_id": appID, "signal_id": signalID})
	require.NoError(t, err)
	item := applications.OutboxItem{
		CandidateID:   candidateID,
		ApplicationID: appID,
		Kind:          applications.OutboxKindInterviewInvite,
		DedupeKey:     applications.InterviewInviteDedupeKey(appID, eventTime, threadID, signalID),
		Payload:       payload,
		Status:        applications.OutboxStatusPending,
		NextAttemptAt: &now,
	}
	inserted, err := f.outbox.Enqueue(f.ctx, item)
	require.NoError(t, err)
	require.True(t, inserted)
	return item
}

func outboxRowByDedupe(t *testing.T, ctx context.Context, db *sql.DB, dedupeKey string) applications.OutboxItem {
	t.Helper()
	var id string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT id FROM application_notification_outbox WHERE dedupe_key = $1`, dedupeKey).Scan(&id))
	item, err := applications.NewOutboxStore(db).Get(ctx, id)
	require.NoError(t, err)
	return *item
}

func TestWorker_DeliversInterviewInviteNoticeWithDetailsAndRetry(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	f.seedApp(t, "app_ivx", "cand_ivx", "opp_ivx", "Backend Engineer", "Acme Ltd")
	f.addWatch(t, "cand_ivx", "conn-cand_ivx", emailinsight.WatchStatusActive)
	eventTime := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	f.addInterviewSignal(t, "cand_ivx", "app_ivx", "sig_ivx", func(sig *emailinsight.Signal) {
		sig.EventTime = &eventTime
		sig.Location = "Nairobi office"
		sig.MeetingLink = "https://meet.example.com/abc"
	})
	item := f.enqueueInterviewNotice(t, "cand_ivx", "app_ivx", "sig_ivx", &eventTime, "thread-sig_ivx")

	// A failed Notification Service send backs off and stays retryable.
	f.notify.setFail(true)
	w := f.worker()
	w.MaxAttempts = 2
	w.RetryBase = 2 * time.Minute
	w.RetryCap = 10 * time.Minute
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Failed)
	row := outboxRowByDedupe(t, f.ctx, f.db, item.DedupeKey)
	require.Equal(t, applications.OutboxStatusPending, row.Status)
	require.Equal(t, 1, row.Attempts)
	require.Empty(t, f.notify.take())

	// Once the service recovers the same row is delivered exactly once.
	f.notify.setFail(false)
	_, err = f.db.ExecContext(f.ctx, `UPDATE application_notification_outbox SET next_attempt_at = now() - interval '1 second' WHERE id = $1`, row.ID)
	require.NoError(t, err)
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Sent)
	msgs := f.notify.take()
	require.Len(t, msgs, 1)
	require.Equal(t, notify.DefaultTemplateInterviewInvite, msgs[0].GetTemplate())
	payload := msgs[0].GetPayload().AsMap()
	require.Equal(t, "app_ivx", payload["application_id"])
	require.Equal(t, "sig_ivx", payload["signal_id"])
	require.Equal(t, "Backend Engineer", payload["job_title"])
	require.Equal(t, "Acme Ltd", payload["employer"])
	require.Equal(t, eventTime.UTC().Format("Mon, 2 Jan 2006 15:04 MST"), payload["interview_time"])
	require.Equal(t, "Nairobi office", payload["location"])
	require.Equal(t, "https://meet.example.com/abc", payload["meeting_link"])
	require.Contains(t, payload["application_url"], "/dashboard/?")
	require.Contains(t, payload["application_url"], "application=app_ivx")
	require.Contains(t, payload["application_url"], "#applications")
	raw := msgs[0].GetPayload().String()
	require.NotContains(t, raw, "SECRET_EXCERPT_MARKER")
	require.NotContains(t, raw, "secret-sender@acme.test")
	require.NotContains(t, raw, "SECRET_BODY_MARKER")

	// Re-enqueueing the same signal/event revision is idempotent and a second
	// worker pass sends nothing more.
	inserted, err := f.outbox.Enqueue(f.ctx, item)
	require.NoError(t, err)
	require.False(t, inserted)
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Claimed)
	require.Empty(t, f.notify.take())
}

func TestWorker_InterviewInviteSuppressesUnsafeAndInactiveStates(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	now := time.Now().UTC()
	future := now.Add(48 * time.Hour)
	past := now.Add(-time.Hour)

	type tc struct {
		name      string
		appID     string
		candidate string
		watch     string
		setup     func(sigID string) (signalID string, candidateID string, eventTime *time.Time, wantOutcome string)
	}
	cases := []tc{
		{
			name: "ignored signal", appID: "app_ignored",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_ignored"
				f.seedApp(t, "app_ignored", c, "opp_ignored", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, c, "app_ignored", sigID, func(s *emailinsight.Signal) {
					s.Status = emailinsight.SignalStatusIgnored
					s.EventTime = &future
				})
				return sigID, c, &future, "signal_ignored"
			},
		},
		{
			name: "superseded signal", appID: "app_super",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_super"
				f.seedApp(t, "app_super", c, "opp_super", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, c, "app_super", sigID, func(s *emailinsight.Signal) {
					s.Status = emailinsight.SignalStatusSuperseded
					s.EventTime = &future
				})
				return sigID, c, &future, "signal_superseded"
			},
		},
		{
			name: "corrected signal", appID: "app_corrected",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_corrected"
				f.seedApp(t, "app_corrected", c, "opp_corrected", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, c, "app_corrected", sigID, func(s *emailinsight.Signal) {
					s.Status = emailinsight.SignalStatusCorrected
					s.EventTime = &future
				})
				return sigID, c, &future, "signal_corrected"
			},
		},
		{
			name: "terminal application", appID: "app_term_iv",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_term_iv"
				f.seedApp(t, "app_term_iv", c, "opp_term_iv", "Role", "Acme")
				hired := applications.SeekerHired
				_, err := f.apps.SetStageByID(f.ctx, c, "app_term_iv", applications.StageUpdate{Stage: &hired})
				require.NoError(t, err)
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, c, "app_term_iv", sigID, func(s *emailinsight.Signal) { s.EventTime = &future })
				return sigID, c, &future, "application_terminal"
			},
		},
		{
			name: "closed job", appID: "app_closed_iv",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_closed_iv"
				f.seedApp(t, "app_closed_iv", c, "opp_closed_iv", "Role", "Acme")
				_, err := f.db.ExecContext(f.ctx, `UPDATE applications SET metadata = metadata || '{"job_closed_at":"2027-01-01T00:00:00Z"}'::jsonb WHERE application_id = 'app_closed_iv'`)
				require.NoError(t, err)
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, c, "app_closed_iv", sigID, func(s *emailinsight.Signal) { s.EventTime = &future })
				return sigID, c, &future, "job_closed"
			},
		},
		{
			name: "paused mailbox", appID: "app_paused_iv",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_paused_iv"
				f.seedApp(t, "app_paused_iv", c, "opp_paused_iv", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusPaused)
				f.addInterviewSignal(t, c, "app_paused_iv", sigID, func(s *emailinsight.Signal) { s.EventTime = &future })
				return sigID, c, &future, "mailbox_paused"
			},
		},
		{
			name: "disconnected mailbox", appID: "app_disc_iv",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_disc_iv"
				f.seedApp(t, "app_disc_iv", c, "opp_disc_iv", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusDisconnected)
				f.addInterviewSignal(t, c, "app_disc_iv", sigID, func(s *emailinsight.Signal) { s.EventTime = &future })
				return sigID, c, &future, "mailbox_disconnected"
			},
		},
		{
			name: "past interview", appID: "app_past_iv",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_past_iv"
				f.seedApp(t, "app_past_iv", c, "opp_past_iv", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, c, "app_past_iv", sigID, func(s *emailinsight.Signal) { s.EventTime = &past })
				return sigID, c, &past, "interview_passed"
			},
		},
		{
			name: "missing signal", appID: "app_missing_sig",
			setup: func(string) (string, string, *time.Time, string) {
				c := "cand_missing_sig"
				f.seedApp(t, "app_missing_sig", c, "opp_missing_sig", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				return "sig_does_not_exist", c, &future, "signal_missing"
			},
		},
		{
			name: "signal owned by another candidate", appID: "app_owner_iv",
			setup: func(string) (string, string, *time.Time, string) {
				c := "cand_owner_iv"
				other := "cand_other_iv"
				f.seedApp(t, "app_owner_iv", c, "opp_owner_iv", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, other, "app_other_iv", "sig_other_iv", func(s *emailinsight.Signal) { s.EventTime = &future })
				return "sig_other_iv", c, &future, "signal_missing"
			},
		},
		{
			name: "candidate mismatch", appID: "app_mismatch_iv",
			setup: func(sigID string) (string, string, *time.Time, string) {
				c := "cand_mismatch_iv"
				f.seedApp(t, "app_mismatch_iv", c, "opp_mismatch_iv", "Role", "Acme")
				f.addWatch(t, c, "conn-"+c, emailinsight.WatchStatusActive)
				f.addInterviewSignal(t, c, "app_mismatch_iv", sigID, func(s *emailinsight.Signal) { s.EventTime = &future })
				return sigID, c, &future, "candidate_mismatch"
			},
		},
	}
	dedupes := map[string]string{}
	for i := range cases {
		c := cases[i]
		sigID, cand, eventTime, _ := c.setup("sig_" + c.appID)
		item := f.enqueueInterviewNotice(t, cand, c.appID, sigID, eventTime, "thread-"+c.appID)
		dedupes[c.appID] = item.DedupeKey
	}
	// The candidate-mismatch row is pointed at another candidate's app id in
	// the item while the loaded app belongs to its owner.
	var mismatchID string
	require.NoError(t, f.db.QueryRowContext(f.ctx,
		`SELECT id FROM application_notification_outbox WHERE application_id = 'app_mismatch_iv'`).Scan(&mismatchID))
	_, err := f.db.ExecContext(f.ctx, `UPDATE application_notification_outbox SET candidate_id = 'someone-else' WHERE id = $1`, mismatchID)
	require.NoError(t, err)

	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Sent)
	require.Equal(t, len(cases), sum.Suppressed)
	require.Empty(t, f.notify.take())
	for i := range cases {
		c := cases[i]
		row := outboxRowByDedupe(t, f.ctx, f.db, dedupes[c.appID])
		require.Equal(t, applications.OutboxStatusSuppressed, row.Status, c.name)
	}
	// Assert the distinct outcomes directly so a wrong suppression reason fails.
	wantOutcomes := map[string]string{
		"app_ignored": "signal_ignored", "app_super": "signal_superseded",
		"app_corrected": "signal_corrected", "app_term_iv": "application_terminal",
		"app_closed_iv": "job_closed", "app_paused_iv": "mailbox_paused",
		"app_disc_iv": "mailbox_disconnected", "app_past_iv": "interview_passed",
		"app_missing_sig": "signal_missing", "app_owner_iv": "signal_missing",
		"app_mismatch_iv": "candidate_mismatch",
	}
	for appID, want := range wantOutcomes {
		row := outboxRowByDedupe(t, f.ctx, f.db, dedupes[appID])
		require.Equal(t, want, row.Outcome, appID)
	}
}

func TestWorker_InterviewInviteQuietHoursDeferAndUnsafeLinkSanitised(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	f.seedApp(t, "app_quiet_iv", "cand_quiet_iv", "opp_quiet_iv", "Backend Engineer", "Acme Ltd")
	f.addWatch(t, "cand_quiet_iv", "conn-cand_quiet_iv", emailinsight.WatchStatusActive)
	f.addInterviewSignal(t, "cand_quiet_iv", "app_quiet_iv", "sig_quiet_iv", func(sig *emailinsight.Signal) {
		sig.MeetingLink = "javascript:alert(1)"
	})
	item := f.enqueueInterviewNotice(t, "cand_quiet_iv", "app_quiet_iv", "sig_quiet_iv", nil, "thread-sig_quiet_iv")

	w := f.worker()
	local := time.Now().UTC()
	w.Now = func() time.Time {
		return time.Date(local.Year(), local.Month(), local.Day(), 23, 0, 0, 0, time.UTC)
	}
	w.QuietLocation = time.UTC
	w.QuietStartHour = 20
	w.QuietEndHour = 8
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Deferred)
	require.Empty(t, f.notify.take())
	row := outboxRowByDedupe(t, f.ctx, f.db, item.DedupeKey)
	require.Equal(t, applications.OutboxStatusPending, row.Status)
	require.Equal(t, 0, row.Attempts)
	require.NotNil(t, row.NextAttemptAt)

	// Deliver outside quiet hours: unsafe meeting links are dropped and absent
	// optional fields render safely.
	_, err = f.db.ExecContext(f.ctx, `UPDATE application_notification_outbox SET next_attempt_at = now() - interval '1 second' WHERE id = $1`, row.ID)
	require.NoError(t, err)
	w.Now = func() time.Time {
		return time.Date(local.Year(), local.Month(), local.Day(), 10, 0, 0, 0, time.UTC)
	}
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Sent)
	msgs := f.notify.take()
	require.Len(t, msgs, 1)
	payload := msgs[0].GetPayload().AsMap()
	require.Equal(t, "", payload["meeting_link"])
	require.Equal(t, "", payload["location"])
	require.Equal(t, "", payload["interview_time"])
	require.NotContains(t, msgs[0].GetPayload().String(), "javascript")
	require.Contains(t, payload["application_url"], "application=app_quiet_iv")
}
