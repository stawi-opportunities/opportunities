//go:build integration

package reminders_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func (f *fixture) settings(t *testing.T, candidate string, followup, interview, deadline bool, delayDays int) {
	t.Helper()
	_, err := f.reminders.UpsertSettings(f.ctx, applications.ReminderSettingsRecord{
		CandidateID: candidate, FollowupOptIn: followup, InterviewOptIn: interview,
		DeadlineOptIn: deadline, FollowupDelayDays: delayDays,
	})
	require.NoError(t, err)
}

func (f *fixture) seedExternalApp(t *testing.T, id, candidate string, submitted time.Time, metadata map[string]any) *applications.Application {
	t.Helper()
	if metadata == nil {
		metadata = map[string]any{"method": "test"}
	}
	app, err := f.apps.Create(f.ctx, applications.Application{
		ApplicationID: id, CandidateID: candidate, OpportunityID: "ext:" + id, MatchID: "m_" + id,
		Status: applications.StatusSubmitted, CurrentStage: "applied", SeekerStage: string(applications.SeekerApplied),
		Source: string(applications.SourceExternal), JobTitle: "Operations Supervisor", EmployerName: "Acme Logistics",
		SubmissionConfirmedAt: &submitted, SubmittedAt: &submitted, Metadata: metadata,
	})
	require.NoError(t, err)
	return app
}

func TestWorker_HearBackPromptOnlyWhenNoResponseEvidence(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	submitted := time.Now().UTC().Add(-10 * 24 * time.Hour)
	f.seedExternalApp(t, "app_control", "cand_control", submitted, nil)
	f.settings(t, "cand_control", true, false, false, 7)

	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Enqueued)
	require.Equal(t, 1, sum.Sent)
	msgs := f.notify.take()
	require.Len(t, msgs, 1)
	require.Equal(t, notify.DefaultTemplateHearBackPrompt, msgs[0].GetTemplate())
	payload := msgs[0].GetPayload().AsMap()
	require.Equal(t, "app_control", payload["application_id"])
	require.Equal(t, "Operations Supervisor", payload["job_title"])
	require.Equal(t, "Acme Logistics", payload["employer"])
	require.Contains(t, payload["application_url"], "/dashboard/?")
	require.Contains(t, payload["application_url"], "application=app_control")

	// One-time; a second pass neither enqueues nor sends another prompt.
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Enqueued)
	require.Zero(t, sum.Claimed)
	require.Empty(t, f.notify.take())
}

func TestWorker_HearBackPromptSuppressedByEvidenceTerminalOrOptOut(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	submitted := time.Now().UTC().Add(-10 * 24 * time.Hour)
	outcomes := applications.NewOutcomeStore(f.db)

	f.seedExternalApp(t, "app_ats", "cand_ats", submitted, nil)
	f.settings(t, "cand_ats", true, false, false, 7)
	_, err := outcomes.Record(f.ctx, applications.OutcomeEventInput{
		CandidateID: "cand_ats", ApplicationID: "app_ats",
		EventType: applications.OutcomeEventEmployer, Outcome: applications.OutcomeInterview,
		Verification: applications.VerificationATSReported, Source: applications.SourceExternal,
		Actor: applications.ActorSystem, OccurredAt: submitted.Add(48 * time.Hour),
		DedupeKey: "ats:app_ats:interview",
	})
	require.NoError(t, err)

	f.seedExternalApp(t, "app_email_outcome", "cand_email_outcome", submitted, nil)
	f.settings(t, "cand_email_outcome", true, false, false, 7)
	_, err = outcomes.Record(f.ctx, applications.OutcomeEventInput{
		CandidateID: "cand_email_outcome", ApplicationID: "app_email_outcome",
		EventType: applications.OutcomeEventStageChanged, Outcome: applications.OutcomeInReview,
		Verification: applications.VerificationEmailDetected, Source: applications.SourceExternal,
		Actor: applications.ActorSystem, OccurredAt: submitted.Add(48 * time.Hour),
		DedupeKey: "email:app_email_outcome:in_review",
	})
	require.NoError(t, err)

	f.seedExternalApp(t, "app_email_signal", "cand_email_signal", submitted, nil)
	f.settings(t, "cand_email_signal", true, false, false, 7)
	_, err = f.db.ExecContext(f.ctx, `
INSERT INTO email_application_signals
  (id, candidate_id, connection_id, mailbox_message_id, application_id, signal_kind, confidence, status, received_at)
VALUES ('sig_1', 'cand_email_signal', 'conn_1', 'msg_1', 'app_email_signal', 'acknowledgement', 0.6, 'suggested', $1)`, submitted)
	require.NoError(t, err)

	f.seedExternalApp(t, "app_terminal", "cand_terminal", submitted, nil)
	f.settings(t, "cand_terminal", true, false, false, 7)
	hired := applications.SeekerHired
	_, err = f.apps.SetStageByID(f.ctx, "cand_terminal", "app_terminal", applications.StageUpdate{Stage: &hired})
	require.NoError(t, err)

	f.seedExternalApp(t, "app_closed", "cand_closed", submitted, map[string]any{"job_closed_at": submitted.Add(time.Hour).Format(time.RFC3339)})
	f.settings(t, "cand_closed", true, false, false, 7)

	f.seedExternalApp(t, "app_opt_out", "cand_opt_out", submitted, nil)
	f.settings(t, "cand_opt_out", false, false, false, 7)

	// A row queued before evidence arrived is suppressed at delivery.
	f.seedExternalApp(t, "app_evidence_late", "cand_evidence_late", submitted, nil)
	f.settings(t, "cand_evidence_late", true, false, false, 7)
	now := time.Now().UTC()
	_, err = f.outbox.Enqueue(f.ctx, applications.OutboxItem{
		ApplicationID: "app_evidence_late", CandidateID: "cand_evidence_late",
		Kind: applications.OutboxKindHearBackPrompt, DedupeKey: "hear_back:app_evidence_late",
		NextAttemptAt: &now,
	})
	require.NoError(t, err)
	_, err = outcomes.Record(f.ctx, applications.OutcomeEventInput{
		CandidateID: "cand_evidence_late", ApplicationID: "app_evidence_late",
		EventType: applications.OutcomeEventStageChanged, Outcome: applications.OutcomeInReview,
		Verification: applications.VerificationEmailDetected, Source: applications.SourceExternal,
		Actor: applications.ActorSystem, OccurredAt: now, DedupeKey: "email:app_evidence_late",
	})
	require.NoError(t, err)

	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Claimed)
	require.Equal(t, 1, sum.Suppressed)
	require.Empty(t, f.notify.take(), "no prompt may fire when ATS/email evidence or a terminal/closed/opted-out state exists")

	// Evidence arriving after the prompt was queued is explicitly recorded.
	f.seedExternalApp(t, "app_ats_late", "cand_ats_late", submitted, nil)
	f.settings(t, "cand_ats_late", true, false, false, 7)
	_, err = f.outbox.Enqueue(f.ctx, applications.OutboxItem{
		ApplicationID: "app_ats_late", CandidateID: "cand_ats_late",
		Kind: applications.OutboxKindHearBackPrompt, DedupeKey: "hear_back:app_ats_late",
		NextAttemptAt: &now,
	})
	require.NoError(t, err)
	_, err = outcomes.Record(f.ctx, applications.OutcomeEventInput{
		CandidateID: "cand_ats_late", ApplicationID: "app_ats_late",
		EventType: applications.OutcomeEventEmployer, Outcome: applications.OutcomeInterview,
		Verification: applications.VerificationATSReported, Source: applications.SourceExternal,
		Actor: applications.ActorSystem, OccurredAt: now, DedupeKey: "ats:app_ats_late",
	})
	require.NoError(t, err)
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Claimed)
	require.Equal(t, 1, sum.Suppressed)
	require.Empty(t, f.notify.take())
}

func TestWorker_DeadlineReminderIdempotentEligibilityAndOptIn(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	now := time.Now().UTC()
	deadline := now.Add(2 * time.Hour)
	app := f.seedExternalApp(t, "app_deadline", "cand_deadline", now.Add(-24*time.Hour), map[string]any{
		"deadline": deadline.Format(time.RFC3339),
	})
	f.settings(t, "cand_deadline", false, false, true, 7)

	rem, created, err := f.reminders.EnsureDeadlineReminder(f.ctx, app.ApplicationID, deadline, now)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, applications.ReminderKindDeadline, rem.Kind)
	require.Equal(t, applications.DeadlineReminderID(app.ApplicationID, deadline), rem.ReminderID)
	// Re-scheduling the same real deadline is idempotent.
	again, created, err := f.reminders.EnsureDeadlineReminder(f.ctx, app.ApplicationID, deadline, now)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, rem.ReminderID, again.ReminderID)

	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Sent)
	msgs := f.notify.take()
	require.Len(t, msgs, 1)
	require.Equal(t, notify.DefaultTemplateDeadlineReminder, msgs[0].GetTemplate())
	payload := msgs[0].GetPayload().AsMap()
	require.Equal(t, "app_deadline", payload["application_id"])
	require.Equal(t, "Operations Supervisor", payload["job_title"])
	require.NotEmpty(t, payload["deadline"])
	require.Contains(t, payload["application_url"], "application=app_deadline")

	// No repeat on the next pass.
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Zero(t, sum.Sent)
	require.Empty(t, f.notify.take())

	// A past/deadline-less reminder is not eligible, and opt-out suppresses delivery.
	past := now.Add(-time.Hour)
	rem, created, err = f.reminders.EnsureDeadlineReminder(f.ctx, app.ApplicationID, past, now)
	require.NoError(t, err)
	require.False(t, created)
	require.Nil(t, rem)

	deadline2 := now.Add(3 * time.Hour)
	app2 := f.seedExternalApp(t, "app_deadline_optout", "cand_deadline_optout", now.Add(-24*time.Hour), map[string]any{
		"deadline": deadline2.Format(time.RFC3339),
	})
	f.settings(t, "cand_deadline_optout", false, false, false, 7)
	_, created, err = f.reminders.EnsureDeadlineReminder(f.ctx, app2.ApplicationID, deadline2, now)
	require.NoError(t, err)
	require.True(t, created)
	sum, err = w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Suppressed)
	require.Empty(t, f.notify.take())

	// Quiet hours defer rather than send.
	deadline3 := now.Add(3 * time.Hour)
	app3 := f.seedExternalApp(t, "app_deadline_quiet", "cand_deadline_quiet", now.Add(-24*time.Hour), map[string]any{
		"deadline": deadline3.Format(time.RFC3339),
	})
	f.settings(t, "cand_deadline_quiet", false, false, true, 7)
	_, created, err = f.reminders.EnsureDeadlineReminder(f.ctx, app3.ApplicationID, deadline3, now)
	require.NoError(t, err)
	require.True(t, created)
	quiet := f.worker()
	quiet.Now = func() time.Time { return now }
	quiet.QuietLocation = time.UTC
	quiet.QuietStartHour = now.Hour()
	quiet.QuietEndHour = (now.Hour() + 1) % 24
	sum, err = quiet.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Deferred)
	require.Empty(t, f.notify.take())
}

func TestWorker_HearBackPromptOwnershipMismatchSuppressed(t *testing.T) {
	f := setup(t)
	defer f.db.Close()
	now := time.Now().UTC()
	f.seedExternalApp(t, "app_owned", "cand_owner", now, nil)
	f.settings(t, "cand_owner", false, false, false, 7)
	_, err := f.outbox.Enqueue(f.ctx, applications.OutboxItem{
		ApplicationID: "app_owned", CandidateID: "cand_other",
		Kind: applications.OutboxKindHearBackPrompt, DedupeKey: "hear_back:app_owned",
		NextAttemptAt: &now,
	})
	require.NoError(t, err)
	w := f.worker()
	sum, err := w.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, sum.Suppressed)
	require.Empty(t, f.notify.take())
	var outcome string
	require.NoError(t, f.db.QueryRowContext(f.ctx,
		`SELECT outcome FROM application_notification_outbox WHERE dedupe_key = 'hear_back:app_owned'`).Scan(&outcome))
	require.Equal(t, "candidate_mismatch", outcome)
}
