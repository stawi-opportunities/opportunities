package emailinsight

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

// interviewNoticeKind reports whether a derived signal is an interview
// invitation or reschedule that should produce one prompt notice.
func interviewNoticeKind(kind string) bool {
	return kind == KindInterviewInvite || kind == KindInterviewChange
}

// maybeEnqueueInterviewNotice queues one candidate notification through the
// shared application outbox when a linked interview signal is actionable.
// Enqueue is idempotent on the signal/event-revision/thread dedupe key, so
// mailbox event replays and duplicate detections never add a second notice.
func (w *Worker) maybeEnqueueInterviewNotice(ctx context.Context, signal *Signal, apps []CandidateApplication, now time.Time) error {
	if w == nil || w.Outbox == nil || signal == nil {
		return nil
	}
	if !interviewNoticeKind(signal.SignalKind) {
		return nil
	}
	if strings.TrimSpace(signal.ApplicationID) == "" {
		return nil
	}
	if signal.Status != SignalStatusSuggested && signal.Status != SignalStatusConfirmed {
		return nil
	}
	if signal.EventTime != nil && !signal.EventTime.IsZero() && !signal.EventTime.After(now) {
		return nil
	}
	var app *CandidateApplication
	for i := range apps {
		if apps[i].ApplicationID == signal.ApplicationID {
			app = &apps[i]
			break
		}
	}
	if app == nil {
		return nil
	}
	if applications.IsTerminalTrackerApplication(app.SeekerStage, applications.Status(app.Status)) {
		return nil
	}
	payload, err := json.Marshal(map[string]any{
		"application_id": signal.ApplicationID,
		"signal_id":      signal.ID,
	})
	if err != nil {
		return fmt.Errorf("emailinsight: encode interview notice payload: %w", err)
	}
	item := applications.OutboxItem{
		CandidateID:   signal.CandidateID,
		ApplicationID: signal.ApplicationID,
		Kind:          applications.OutboxKindInterviewInvite,
		DedupeKey: applications.InterviewInviteDedupeKey(
			signal.ApplicationID, signal.EventTime, signal.ThreadID, signal.ID,
		),
		Payload:       payload,
		Status:        applications.OutboxStatusPending,
		NextAttemptAt: &now,
	}
	if _, err := w.Outbox.Enqueue(ctx, item); err != nil {
		return fmt.Errorf("emailinsight: enqueue interview notice: %w", err)
	}
	return nil
}

// LogInterviewNoticeError records a non-fatal notice enqueue warning while
// keeping the worker pass result visible through the returned error.
func logInterviewNoticeError(ctx context.Context, err error, signal *Signal) {
	if err == nil || signal == nil {
		return
	}
	util.Log(ctx).WithError(err).WithField("signal_id", signal.ID).
		WithField("candidate_id", signal.CandidateID).Warn("email-insight: enqueue interview notice failed")
}
