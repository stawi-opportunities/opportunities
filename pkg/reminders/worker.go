// Package reminders delivers candidate tracker notifications through the
// platform Notification Service and sweeps tracked jobs that closed.
package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"github.com/rs/xid"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// Worker drains application_notification_outbox through NotificationService.
// It respects reminder opt-ins, reminder/interview state, terminal application
// stages, quiet hours and bounded retry/backoff. When the notification client
// is absent it is a graceful no-op: queued rows stay pending and nothing loops.
type Worker struct {
	Outbox       *applications.OutboxStore
	Applications *applications.Store
	Reminders    *applications.RemindersStore
	Interviews   *applications.InterviewStore
	Signals      *emailinsight.Store
	Notify       notificationv1connect.NotificationServiceClient
	Templates    notify.Templates
	ProfileID    func(ctx context.Context, candidateID string) string
	SiteURL      string

	Interval    time.Duration
	Lease       time.Duration
	Batch       int
	MaxAttempts int
	RetryBase   time.Duration
	RetryCap    time.Duration
	Retention   time.Duration

	QuietStartHour int
	QuietEndHour   int
	QuietLocation  *time.Location
	Now            func() time.Time
}

// Summary is one worker pass's outcome.
type Summary struct {
	Enqueued   int
	Claimed    int
	Sent       int
	Suppressed int
	Deferred   int
	Failed     int
}

func (w *Worker) now() time.Time {
	if w != nil && w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

func (w *Worker) interval() time.Duration {
	if w != nil && w.Interval > 0 {
		return w.Interval
	}
	return time.Minute
}

func (w *Worker) lease() time.Duration {
	if w != nil && w.Lease > 0 {
		return w.Lease
	}
	return 2 * time.Minute
}

func (w *Worker) batch() int {
	if w != nil && w.Batch > 0 && w.Batch <= 500 {
		return w.Batch
	}
	return 50
}

func (w *Worker) maxAttempts() int {
	if w != nil && w.MaxAttempts > 0 {
		return w.MaxAttempts
	}
	return 8
}

func (w *Worker) retryBase() time.Duration {
	if w != nil && w.RetryBase > 0 {
		return w.RetryBase
	}
	return time.Minute
}

func (w *Worker) retryCap() time.Duration {
	if w != nil && w.RetryCap > 0 {
		return w.RetryCap
	}
	return time.Hour
}

func (w *Worker) retention() time.Duration {
	if w != nil && w.Retention > 0 {
		return w.Retention
	}
	return 30 * 24 * time.Hour
}

func (w *Worker) quietLocation() *time.Location {
	if w != nil && w.QuietLocation != nil {
		return w.QuietLocation
	}
	return time.UTC
}

func (w *Worker) enabled() bool {
	return w != nil && w.Outbox != nil && w.Applications != nil && w.Notify != nil
}

// Cleanup deletes settled outbox rows older than the retention window.
func (w *Worker) Cleanup(ctx context.Context) error {
	if w == nil || w.Outbox == nil {
		return nil
	}
	_, err := w.Outbox.Cleanup(ctx, w.retention())
	return err
}

// Loop runs the delivery pass until ctx is cancelled. Register through
// background.Option alongside the other matching loops.
func (w *Worker) Loop() background.Loop {
	return background.Loop{Name: "reminder-delivery", Run: func(ctx context.Context) error {
		if !w.enabled() {
			<-ctx.Done()
			return nil
		}
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-timer.C:
				passCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				sum, err := w.RunOnce(passCtx)
				if err != nil && passCtx.Err() == nil {
					util.Log(ctx).WithError(err).Error("reminder-delivery: worker pass failed")
				} else if sum.Claimed > 0 || sum.Enqueued > 0 || sum.Suppressed > 0 {
					util.Log(ctx).WithField("enqueued", sum.Enqueued).WithField("claimed", sum.Claimed).
						WithField("sent", sum.Sent).WithField("suppressed", sum.Suppressed).
						WithField("deferred", sum.Deferred).WithField("failed", sum.Failed).
						Info("reminder-delivery: worker pass complete")
				}
				if _, cErr := w.Outbox.Cleanup(passCtx, w.retention()); cErr != nil && passCtx.Err() == nil {
					util.Log(ctx).WithError(cErr).Warn("reminder-delivery: cleanup failed")
				}
				cancel()
				timer.Reset(w.interval())
			}
		}
	}}
}

// RunOnce self-heals due reminder scheduling, claims one bounded batch of
// outbox rows and delivers/suppresses/defers each. Disabled notification
// configuration is a graceful no-op returning an empty summary.
func (w *Worker) RunOnce(ctx context.Context) (Summary, error) {
	var sum Summary
	if !w.enabled() || w.Reminders == nil || w.Interviews == nil {
		return sum, nil
	}
	now := w.now()
	enqueued, err := w.Outbox.EnqueueDueReminders(ctx, now, w.batch())
	if err != nil {
		return sum, err
	}
	sum.Enqueued = enqueued
	prompts, err := w.Outbox.EnqueueHearBackPrompts(ctx, now, w.batch())
	if err != nil {
		return sum, err
	}
	sum.Enqueued += prompts
	token := xid.New().String()
	items, err := w.Outbox.ClaimDue(ctx, token, w.lease(), w.batch(), w.maxAttempts())
	if err != nil {
		return sum, err
	}
	sum.Claimed = len(items)
	for i := range items {
		item := items[i]
		if err := w.Outbox.Renew(ctx, item.ID, token, w.lease()); err != nil {
			if !errors.Is(err, applications.ErrOutboxNotHeld) {
				sum.Failed++
				util.Log(ctx).WithError(err).WithField("outbox_id", item.ID).Warn("reminder-delivery: renew lease failed")
			}
			continue
		}
		res := w.deliver(ctx, item, now)
		switch res.kind {
		case outcomeSent:
			if err := w.Outbox.MarkSent(ctx, item.ID, token); err != nil {
				sum.Failed++
				util.Log(ctx).WithError(err).WithField("outbox_id", item.ID).Warn("reminder-delivery: mark sent failed")
				continue
			}
			if item.Kind != applications.OutboxKindJobClosed && item.ReminderID != "" && w.Reminders != nil {
				if mErr := w.Reminders.MarkNotified(ctx, item.ReminderID, now); mErr != nil {
					util.Log(ctx).WithError(mErr).WithField("reminder_id", item.ReminderID).Warn("reminder-delivery: mark reminder notified failed")
				}
			}
			sum.Sent++
		case outcomeSuppressed:
			if err := w.Outbox.SuppressHeld(ctx, item.ID, token, res.reason); err != nil {
				sum.Failed++
				util.Log(ctx).WithError(err).WithField("outbox_id", item.ID).Warn("reminder-delivery: suppress failed")
				continue
			}
			sum.Suppressed++
		case outcomeDeferred:
			delay := time.Until(res.deferUntil)
			if w.Now != nil {
				delay = res.deferUntil.Sub(now)
			}
			if delay < 0 {
				delay = 0
			}
			if err := w.Outbox.Defer(ctx, item.ID, token, delay); err != nil {
				sum.Failed++
				util.Log(ctx).WithError(err).WithField("outbox_id", item.ID).Warn("reminder-delivery: defer failed")
				continue
			}
			sum.Deferred++
		case outcomeFailed:
			backoff := leasedoutbox.Backoff(w.retryBase(), w.retryCap(), item.Attempts)
			if err := w.Outbox.MarkFailed(ctx, item.ID, token, backoff, w.maxAttempts(), res.err.Error()); err != nil {
				sum.Failed++
				util.Log(ctx).WithError(err).WithField("outbox_id", item.ID).Warn("reminder-delivery: mark failed failed")
				continue
			}
			sum.Failed++
			util.Log(ctx).WithError(res.err).WithField("outbox_id", item.ID).WithField("attempts", item.Attempts).
				WithField("next_attempt_in", backoff.String()).Warn("reminder-delivery: send failed; will retry")
		}
	}
	return sum, nil
}

type outcomeKind int

const (
	outcomeSent outcomeKind = iota
	outcomeSuppressed
	outcomeDeferred
	outcomeFailed
)

type deliveryResult struct {
	kind       outcomeKind
	reason     string
	deferUntil time.Time
	err        error
}

func sent() deliveryResult { return deliveryResult{kind: outcomeSent} }
func suppressed(reason string) deliveryResult {
	return deliveryResult{kind: outcomeSuppressed, reason: reason}
}
func failed(err error) deliveryResult { return deliveryResult{kind: outcomeFailed, err: err} }

func (w *Worker) deliver(ctx context.Context, item applications.OutboxItem, now time.Time) deliveryResult {
	if item.Kind == applications.OutboxKindInterviewInvite {
		app, err := w.Applications.GetByID(ctx, item.ApplicationID)
		if errors.Is(err, applications.ErrNotFound) {
			return suppressed("application_missing")
		}
		if err != nil {
			return failed(fmt.Errorf("load application: %w", err))
		}
		if terminalApplication(app) {
			return suppressed("application_terminal")
		}
		return w.deliverInterviewInvite(ctx, app, item, now)
	}
	if item.Kind != applications.OutboxKindJobClosed &&
		item.Kind != applications.OutboxKindHearBackPrompt && item.ReminderID == "" {
		return suppressed("reminder_missing")
	}
	app, err := w.Applications.GetByID(ctx, item.ApplicationID)
	if errors.Is(err, applications.ErrNotFound) {
		return suppressed("application_missing")
	}
	if err != nil {
		return failed(fmt.Errorf("load application: %w", err))
	}
	if item.CandidateID != "" && item.CandidateID != app.CandidateID {
		return suppressed("candidate_mismatch")
	}
	if terminalApplication(app) {
		return suppressed("application_terminal")
	}
	switch item.Kind {
	case applications.OutboxKindJobClosed:
		return w.deliverJobClosed(ctx, app, item, now)
	case applications.OutboxKindReminderDue, applications.OutboxKindInterviewReminder, applications.OutboxKindDeadlineReminder:
		return w.deliverReminder(ctx, app, item, now)
	case applications.OutboxKindHearBackPrompt:
		return w.deliverHearBack(ctx, app, item, now)
	default:
		return suppressed("unknown_kind")
	}
}

func terminalApplication(app *applications.Application) bool {
	if app.Status.IsTerminal() {
		return true
	}
	if st, ok := applications.CanonicalSeekerStage(app.SeekerStage); ok && applications.IsTerminalSeekerStage(st) {
		return true
	}
	return applications.IsTerminalSeekerStage(applications.CanonicalTrackerStage(app.SeekerStage, app.Status))
}

func (w *Worker) deliverReminder(ctx context.Context, app *applications.Application, item applications.OutboxItem, now time.Time) deliveryResult {
	rem, err := w.Reminders.Get(ctx, item.ReminderID)
	if errors.Is(err, applications.ErrNotFound) {
		return suppressed("reminder_missing")
	}
	if err != nil {
		return failed(fmt.Errorf("load reminder: %w", err))
	}
	if rem.DeletedAt != nil {
		return suppressed("reminder_deleted")
	}
	if rem.ApplicationID != app.ApplicationID {
		return suppressed("reminder_mismatch")
	}
	if rem.Status != applications.ReminderPending {
		return suppressed("reminder_" + string(rem.Status))
	}
	if rem.DueAt.After(now) {
		return suppressed("reminder_rescheduled")
	}
	if rem.LastNotifiedAt != nil && !rem.LastNotifiedAt.Before(rem.DueAt) {
		return suppressed("already_notified")
	}
	if metadataString(app.Metadata, "job_closed_at") != "" {
		return suppressed("job_closed")
	}
	settings, err := w.Reminders.GetSettings(ctx, app.CandidateID)
	if err != nil {
		return failed(fmt.Errorf("load reminder settings: %w", err))
	}
	expectedKind := applications.OutboxKindReminderDue
	switch rem.Kind {
	case applications.ReminderKindInterview:
		expectedKind = applications.OutboxKindInterviewReminder
	case applications.ReminderKindDeadline:
		expectedKind = applications.OutboxKindDeadlineReminder
	}
	if item.Kind != expectedKind {
		return suppressed("reminder_kind_mismatch")
	}
	switch rem.Kind {
	case applications.ReminderKindFollowup:
		if !settings.FollowupOptIn {
			return suppressed("opted_out")
		}
	case applications.ReminderKindInterview:
		if !settings.InterviewOptIn {
			return suppressed("opted_out")
		}
	case applications.ReminderKindDeadline:
		if !settings.DeadlineOptIn {
			return suppressed("opted_out")
		}
	}
	job := w.loadJob(ctx, app)
	title, employer := appTitleEmployer(app, job)
	vars := map[string]any{
		"application_id":  app.ApplicationID,
		"reminder_id":     rem.ReminderID,
		"job_title":       title,
		"employer":        employer,
		"application_url": applicationURL(w.SiteURL, app.ApplicationID, rem.ReminderID, rem.InterviewID),
		"reminder_url":    applicationURL(w.SiteURL, app.ApplicationID, rem.ReminderID, rem.InterviewID),
	}
	template := w.Templates.ReminderDueTemplate()
	priority := notificationv1.PRIORITY_LOW
	switch rem.Kind {
	case applications.ReminderKindInterview:
		iv, err := w.Interviews.Get(ctx, rem.InterviewID)
		if errors.Is(err, applications.ErrNotFound) {
			return suppressed("interview_missing")
		}
		if err != nil {
			return failed(fmt.Errorf("load interview: %w", err))
		}
		if iv.ApplicationID != app.ApplicationID {
			return suppressed("interview_mismatch")
		}
		if iv.Status != "scheduled" {
			return suppressed("interview_" + iv.Status)
		}
		if iv.ScheduledAt == nil || iv.ScheduledAt.IsZero() || !iv.ScheduledAt.After(now) {
			return suppressed("interview_passed")
		}
		loc := w.quietLocation()
		if strings.TrimSpace(iv.Timezone) != "" {
			if parsed, locErr := time.LoadLocation(strings.TrimSpace(iv.Timezone)); locErr == nil {
				loc = parsed
			}
		}
		if until, quiet := w.quietUntil(now, loc); quiet {
			return deliveryResult{kind: outcomeDeferred, deferUntil: until}
		}
		vars["interview_id"] = iv.InterviewID
		vars["scheduled_local"] = iv.ScheduledAt.In(loc).Format("Mon, 2 Jan 2006 15:04 MST")
		vars["location"] = iv.Location
		vars["meeting_link"] = iv.MeetingLink
		template = w.Templates.InterviewReminderTemplate()
		priority = notificationv1.PRIORITY_HIGH
	case applications.ReminderKindDeadline:
		deadline := applications.ApplicationDeadline(app, job)
		if deadline == nil {
			return suppressed("deadline_missing")
		}
		if !deadline.After(now) {
			return suppressed("deadline_passed")
		}
		if until, quiet := w.quietUntil(now, w.quietLocation()); quiet {
			return deliveryResult{kind: outcomeDeferred, deferUntil: until}
		}
		vars["deadline"] = deadline.UTC().Format("Mon, 2 Jan 2006 15:04 UTC")
		template = w.Templates.DeadlineReminderTemplate()
	default:
		if until, quiet := w.quietUntil(now, w.quietLocation()); quiet {
			return deliveryResult{kind: outcomeDeferred, deferUntil: until}
		}
	}
	if err := w.send(ctx, app, item, template, vars, priority); err != nil {
		if errors.Is(err, notify.ErrNoContact) {
			return suppressed("no_recipient")
		}
		return failed(err)
	}
	return sent()
}

func (w *Worker) deliverHearBack(ctx context.Context, app *applications.Application, item applications.OutboxItem, now time.Time) deliveryResult {
	settings, err := w.Reminders.GetSettings(ctx, app.CandidateID)
	if err != nil {
		return failed(fmt.Errorf("load reminder settings: %w", err))
	}
	if !settings.FollowupOptIn {
		return suppressed("opted_out")
	}
	reason, err := w.Applications.ResponseEvidenceReason(ctx, app)
	if err != nil {
		return failed(fmt.Errorf("check response evidence: %w", err))
	}
	if reason != "" {
		return suppressed("evidence_" + reason)
	}
	if until, quiet := w.quietUntil(now, w.quietLocation()); quiet {
		return deliveryResult{kind: outcomeDeferred, deferUntil: until}
	}
	job := w.loadJob(ctx, app)
	title, employer := appTitleEmployer(app, job)
	vars := map[string]any{
		"application_id":  app.ApplicationID,
		"job_title":       title,
		"employer":        employer,
		"application_url": applicationURL(w.SiteURL, app.ApplicationID, "", ""),
	}
	if err := w.send(ctx, app, item, w.Templates.HearBackPromptTemplate(), vars, notificationv1.PRIORITY_LOW); err != nil {
		if errors.Is(err, notify.ErrNoContact) {
			return suppressed("no_recipient")
		}
		return failed(err)
	}
	return sent()
}

func (w *Worker) deliverInterviewInvite(ctx context.Context, app *applications.Application, item applications.OutboxItem, now time.Time) deliveryResult {
	if item.CandidateID != "" && item.CandidateID != app.CandidateID {
		return suppressed("candidate_mismatch")
	}
	if metadataString(app.Metadata, "job_closed_at") != "" {
		return suppressed("job_closed")
	}
	if w.Signals == nil {
		return suppressed("signal_store_unavailable")
	}
	var payload struct {
		SignalID string `json:"signal_id"`
	}
	if len(item.Payload) > 0 {
		if err := json.Unmarshal(item.Payload, &payload); err != nil {
			return suppressed("payload_invalid")
		}
	}
	signalID := strings.TrimSpace(payload.SignalID)
	if signalID == "" {
		return suppressed("signal_missing")
	}
	sig, err := w.Signals.SignalByID(ctx, app.CandidateID, signalID)
	if errors.Is(err, emailinsight.ErrNotFound) {
		return suppressed("signal_missing")
	}
	if err != nil {
		return failed(fmt.Errorf("load email signal: %w", err))
	}
	if sig.ApplicationID != app.ApplicationID {
		return suppressed("signal_mismatch")
	}
	if sig.SignalKind != emailinsight.KindInterviewInvite && sig.SignalKind != emailinsight.KindInterviewChange {
		return suppressed("signal_kind_mismatch")
	}
	switch sig.Status {
	case emailinsight.SignalStatusSuggested, emailinsight.SignalStatusConfirmed:
	case emailinsight.SignalStatusIgnored:
		return suppressed("signal_ignored")
	case emailinsight.SignalStatusSuperseded:
		return suppressed("signal_superseded")
	case emailinsight.SignalStatusCorrected:
		return suppressed("signal_corrected")
	default:
		return suppressed("signal_" + strings.TrimSpace(sig.Status))
	}
	watchStatus, err := w.Signals.WatchStatus(ctx, app.CandidateID, sig.ConnectionID)
	if errors.Is(err, emailinsight.ErrNotFound) {
		return suppressed("mailbox_missing")
	}
	if err != nil {
		return failed(fmt.Errorf("load mailbox watch status: %w", err))
	}
	switch watchStatus {
	case emailinsight.WatchStatusActive:
	case emailinsight.WatchStatusPaused:
		return suppressed("mailbox_paused")
	case emailinsight.WatchStatusDisconnected:
		return suppressed("mailbox_disconnected")
	default:
		return suppressed("mailbox_" + strings.TrimSpace(watchStatus))
	}
	if sig.EventTime != nil && !sig.EventTime.IsZero() && !sig.EventTime.After(now) {
		return suppressed("interview_passed")
	}
	if until, quiet := w.quietUntil(now, w.quietLocation()); quiet {
		return deliveryResult{kind: outcomeDeferred, deferUntil: until}
	}
	job := w.loadJob(ctx, app)
	title, employer := interviewNoticeTitleEmployer(app, sig, job)
	vars := map[string]any{
		"application_id":  app.ApplicationID,
		"signal_id":       sig.ID,
		"job_title":       title,
		"employer":        employer,
		"interview_time":  formatInterviewTime(sig.EventTime),
		"location":        strings.TrimSpace(sig.Location),
		"meeting_link":    safeMeetingLink(sig.MeetingLink),
		"application_url": applicationURL(w.SiteURL, app.ApplicationID, "", ""),
	}
	if err := w.send(ctx, app, item, w.Templates.InterviewInviteTemplate(), vars, notificationv1.PRIORITY_HIGH); err != nil {
		if errors.Is(err, notify.ErrNoContact) {
			return suppressed("no_recipient")
		}
		return failed(err)
	}
	return sent()
}

func interviewNoticeTitleEmployer(app *applications.Application, sig *emailinsight.Signal, job *applications.JobContext) (string, string) {
	title := strings.TrimSpace(app.JobTitle)
	employer := strings.TrimSpace(app.EmployerName)
	if title == "" {
		title = strings.TrimSpace(sig.Role)
	}
	if employer == "" {
		employer = strings.TrimSpace(sig.Employer)
	}
	if job != nil {
		if title == "" {
			title = strings.TrimSpace(job.Title)
		}
		if employer == "" {
			employer = strings.TrimSpace(job.Employer)
		}
	}
	if title == "" {
		title = "the role"
	}
	return title, employer
}

func formatInterviewTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format("Mon, 2 Jan 2006 15:04 MST")
}

func safeMeetingLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1000 || strings.ContainsAny(raw, " \r\n\t") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func (w *Worker) deliverJobClosed(ctx context.Context, app *applications.Application, item applications.OutboxItem, now time.Time) deliveryResult {
	job := w.loadJob(ctx, app)
	title, employer := appTitleEmployer(app, job)
	vars := map[string]any{
		"application_id":  app.ApplicationID,
		"job_title":       title,
		"employer":        employer,
		"reason":          metadataString(app.Metadata, "job_closed_reason"),
		"application_url": applicationURL(w.SiteURL, app.ApplicationID, "", ""),
	}
	if err := w.send(ctx, app, item, w.Templates.JobClosedTemplate(), vars, notificationv1.PRIORITY_HIGH); err != nil {
		if errors.Is(err, notify.ErrNoContact) {
			return suppressed("no_recipient")
		}
		return failed(err)
	}
	return sent()
}

func (w *Worker) send(ctx context.Context, app *applications.Application, item applications.OutboxItem, template string, vars map[string]any, priority notificationv1.PRIORITY) error {
	profileID := app.CandidateID
	if w.ProfileID != nil {
		if resolved := strings.TrimSpace(w.ProfileID(ctx, app.CandidateID)); resolved != "" {
			profileID = resolved
		}
	}
	return notify.Send(ctx, w.Notify, notify.Message{
		ID:          item.ID,
		Template:    template,
		ProfileID:   profileID,
		Variables:   vars,
		Priority:    priority,
		PrioritySet: true,
	})
}

func (w *Worker) loadJob(ctx context.Context, app *applications.Application) *applications.JobContext {
	if w.Applications == nil || app == nil || app.OpportunityID == "" {
		return nil
	}
	job, err := w.Applications.JobContext(ctx, app.OpportunityID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("application_id", app.ApplicationID).Warn("reminder-delivery: load job context failed")
		return nil
	}
	if (job == nil || job.Title == "" || job.Employer == "") && strings.HasPrefix(app.OpportunityID, "stawi_hire:") {
		// Stawi Hire tracker rows use stawi_hire:<job id>; the public listing
		// row (when present) is keyed by the job id alone.
		if fallback, fErr := w.Applications.JobContext(ctx, strings.TrimPrefix(app.OpportunityID, "stawi_hire:")); fErr == nil && fallback != nil {
			job = fallback
		}
	}
	return job
}

func appTitleEmployer(app *applications.Application, job *applications.JobContext) (string, string) {
	title, employer := strings.TrimSpace(app.JobTitle), strings.TrimSpace(app.EmployerName)
	if job != nil {
		if title == "" {
			title = strings.TrimSpace(job.Title)
		}
		if employer == "" {
			employer = strings.TrimSpace(job.Employer)
		}
	}
	if title == "" {
		title = "the role"
	}
	return title, employer
}

func applicationURL(siteURL, applicationID, reminderID, interviewID string) string {
	base := strings.TrimRight(strings.TrimSpace(siteURL), "/")
	if base == "" {
		base = "https://stawicv.com"
	}
	q := url.Values{}
	if applicationID != "" {
		q.Set("application", applicationID)
	}
	if reminderID != "" {
		q.Set("reminder", reminderID)
	}
	if interviewID != "" {
		q.Set("interview", interviewID)
	}
	return base + "/dashboard/?" + q.Encode() + "#applications"
}

func metadataString(md map[string]any, key string) string {
	if md == nil {
		return ""
	}
	if v, ok := md[key].(string); ok {
		return v
	}
	return ""
}

// quietUntil reports whether now falls inside the configured local quiet
// hours and, if so, when the window ends. Invalid/equal hours disable it.
func (w *Worker) quietUntil(now time.Time, loc *time.Location) (time.Time, bool) {
	if w == nil || loc == nil {
		return time.Time{}, false
	}
	start, end := w.QuietStartHour, w.QuietEndHour
	if start < 0 || start > 23 || end < 0 || end > 23 || start == end {
		return time.Time{}, false
	}
	local := now.In(loc)
	hour := local.Hour()
	inQuiet := false
	if start < end {
		inQuiet = hour >= start && hour < end
	} else {
		inQuiet = hour >= start || hour < end
	}
	if !inQuiet {
		return time.Time{}, false
	}
	y, m, d := local.Date()
	until := time.Date(y, m, d, end, 0, 0, 0, loc)
	if !until.After(local) {
		until = until.AddDate(0, 0, 1)
	}
	return until, true
}
