package emailinsight

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"github.com/rs/xid"

	mailboxv1 "github.com/antinvestor/service-mailbox/apps/default/gen/mailbox/v1"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/background"
)

// Worker polls the Mailbox Service event stream for each watch, classifies
// application-relevant messages and writes derived email_application_signals.
// Leases in email_mailbox_watches make multiple matching replicas safe.
type Worker struct {
	Store        *Store
	Mailbox      MailboxClient
	Classifier   Classifier
	Applications *applications.Store
	Outcomes     *applications.OutcomeStore
	// Outbox receives interview invitation notices for delivery through the
	// shared application notification outbox. Nil disables notice enqueueing.
	Outbox             *applications.OutboxStore
	Interval           time.Duration
	Lease              time.Duration
	EventsLimit        int32
	Batch              int
	MaxPages           int
	AutoApplyThreshold float64
	MinConfidence      float64
	// KindThresholds optionally overrides the proposed per-kind confidence
	// thresholds (see DefaultKindThresholds). The effective threshold is never
	// below MinConfidence.
	KindThresholds map[string]float64
	// Prompts / PromptsEnabled are the gated outbound prompt channel. They
	// stay zero/nil by default: WhatsApp prompts remain off until P1-09.
	Prompts        PromptSender
	PromptsEnabled bool
	Now            func() time.Time
}

// Summary is one worker pass's outcome (for logs/health).
type Summary struct {
	Watches     int
	Processed   int
	Signals     int
	AutoApplied int
	Errors      int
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
	return 2 * time.Minute
}

func (w *Worker) lease() time.Duration {
	if w != nil && w.Lease > 0 {
		return w.Lease
	}
	return 5 * time.Minute
}

func (w *Worker) eventsLimit() int32 {
	if w != nil && w.EventsLimit > 0 && w.EventsLimit <= 200 {
		return w.EventsLimit
	}
	return 100
}

func (w *Worker) batch() int {
	if w != nil && w.Batch > 0 && w.Batch <= 100 {
		return w.Batch
	}
	return 10
}

func (w *Worker) maxPages() int {
	if w != nil && w.MaxPages > 0 && w.MaxPages <= 20 {
		return w.MaxPages
	}
	return 5
}

func (w *Worker) autoApplyThreshold() float64 {
	if w != nil && w.AutoApplyThreshold > 0 {
		return w.AutoApplyThreshold
	}
	return 0.90
}

func (w *Worker) minConfidence() float64 {
	if w != nil && w.MinConfidence > 0 {
		return w.MinConfidence
	}
	return 0.45
}

// Loop runs the worker until the service context is cancelled. One failed pass
// is logged and retried; it never stops the matching service.
func (w *Worker) Loop() background.Loop {
	return background.Loop{Name: "email-insight", Run: func(ctx context.Context) error {
		// Poll promptly after boot so a newly connected mailbox is processed
		// without waiting a whole interval.
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-timer.C:
				w.runPass(ctx)
				timer.Reset(w.interval())
			}
		}
	}}
}

func (w *Worker) runPass(ctx context.Context) {
	passCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	sum, err := w.RunOnce(passCtx)
	if err != nil {
		util.Log(ctx).WithError(err).Error("email-insight: worker pass failed")
		return
	}
	if sum.Watches > 0 || sum.Signals > 0 || sum.Errors > 0 {
		util.Log(ctx).WithField("watches", sum.Watches).WithField("processed", sum.Processed).
			WithField("signals", sum.Signals).WithField("auto_applied", sum.AutoApplied).
			WithField("errors", sum.Errors).Info("email-insight: worker pass complete")
	}
}

// RunOnce claims due watches and processes bounded event pages.
func (w *Worker) RunOnce(ctx context.Context) (Summary, error) {
	var sum Summary
	if w == nil || w.Store == nil || w.Mailbox == nil || w.Classifier == nil {
		return sum, nil
	}
	for i := 0; i < w.batch(); i++ {
		now := w.now()
		watch, err := w.Store.ClaimDueWatch(ctx, now, w.lease())
		if err != nil {
			return sum, err
		}
		if watch == nil {
			break
		}
		sum.Watches++
		res := w.processWatch(ctx, watch, now)
		sum.Processed += res.processed
		sum.Signals += res.signals
		sum.AutoApplied += res.autoApplied
		if res.err != nil {
			sum.Errors++
			code := "worker_failed"
			if errors.Is(res.err, context.Canceled) || errors.Is(res.err, context.DeadlineExceeded) {
				code = "worker_timeout"
			}
			backoff := w.backoff(watch.LastErrorCode, res.err)
			if finishErr := w.Store.FinishWatch(ctx, watch.ID, res.cursor, now.Add(backoff), code, res.processed > 0, now); finishErr != nil {
				util.Log(ctx).WithError(finishErr).WithField("connection_id", watch.ConnectionID).Warn("email-insight: finish failed watch failed")
			}
			util.Log(ctx).WithError(res.err).WithField("connection_id", watch.ConnectionID).
				WithField("candidate_id", watch.CandidateID).Warn("email-insight: watch processing failed")
			continue
		}
		next := now.Add(w.interval())
		if res.more {
			next = now.Add(10 * time.Second)
		}
		if err := w.Store.FinishWatch(ctx, watch.ID, res.cursor, next, "", res.processed > 0, now); err != nil {
			sum.Errors++
			util.Log(ctx).WithError(err).WithField("connection_id", watch.ConnectionID).Warn("email-insight: finish watch failed")
		}
	}
	return sum, nil
}

func (w *Worker) backoff(prev string, err error) time.Duration {
	// Consecutive failures increase the pause, capped at 15 minutes. The
	// watch's LastErrorCode non-empty means the previous attempt failed too.
	base := 30 * time.Second
	if strings.TrimSpace(prev) != "" {
		base = 2 * time.Minute
	}
	if errors.Is(err, context.DeadlineExceeded) {
		base = 5 * time.Minute
	}
	return base
}

type watchResult struct {
	cursor      int64
	processed   int
	signals     int
	autoApplied int
	more        bool
	err         error
}

func (w *Worker) processWatch(ctx context.Context, watch *MailboxWatch, now time.Time) watchResult {
	res := watchResult{cursor: watch.EventCursor}
	apps, err := w.Store.ApplicationsForCandidate(ctx, watch.CandidateID)
	if err != nil {
		res.err = err
		return res
	}
	limit := w.eventsLimit()
	for page := 0; page < w.maxPages(); page++ {
		resp, listErr := w.Mailbox.ListEvents(ctx, &mailboxv1.ListEventsRequest{
			ProfileId:     watch.CandidateID,
			ConnectionId:  watch.ConnectionID,
			AfterSequence: res.cursor,
			Limit:         limit,
		})
		if listErr != nil {
			res.err = fmt.Errorf("mailbox list events: %w", listErr)
			if connectCodeNotFound(listErr) {
				// The connection no longer exists in the Mailbox Service
				// (erased or disconnected externally): stop polling.
				_ = w.Store.SetWatchStatus(ctx, watch.CandidateID, watch.ConnectionID, WatchStatusDisconnected, now)
				res.err = nil
			}
			return res
		}
		events := resp.GetEvents()
		if len(events) == 0 {
			return res
		}
		// The stream is ordered by sequence; process only new events.
		advanced := false
		for _, ev := range events {
			if ev.GetSequence() <= res.cursor {
				continue
			}
			status, signals, auto, eventErr := w.handleEvent(ctx, watch, ev, apps, now)
			if eventErr != nil {
				res.err = eventErr
				return res
			}
			res.cursor = ev.GetSequence()
			res.processed++
			res.signals += signals
			res.autoApplied += auto
			advanced = true
			if status != "" {
				if statusErr := w.Store.SetWatchStatus(ctx, watch.CandidateID, watch.ConnectionID, status, now); statusErr != nil {
					res.err = statusErr
					return res
				}
				if status != WatchStatusActive {
					return res
				}
			}
		}
		if len(events) < int(limit) || !advanced {
			return res
		}
		res.more = true
	}
	return res
}

func (w *Worker) handleEvent(ctx context.Context, watch *MailboxWatch, ev *mailboxv1.MailboxEvent, apps []CandidateApplication, now time.Time) (string, int, int, error) {
	switch ev.GetType() {
	case mailboxv1.EventType_EVENT_TYPE_CONNECTION_DISCONNECTED:
		return WatchStatusDisconnected, 0, 0, nil
	case mailboxv1.EventType_EVENT_TYPE_CONNECTION_PAUSED:
		return WatchStatusPaused, 0, 0, nil
	case mailboxv1.EventType_EVENT_TYPE_CONNECTION_RESUMED, mailboxv1.EventType_EVENT_TYPE_CONNECTION_CONNECTED:
		if watch.Status != WatchStatusActive {
			return WatchStatusActive, 0, 0, nil
		}
		return "", 0, 0, nil
	case mailboxv1.EventType_EVENT_TYPE_MESSAGE_DELETED:
		if strings.TrimSpace(ev.GetMessageId()) != "" {
			if err := w.Store.SupersedeMessageSignals(ctx, watch.CandidateID, watch.ConnectionID, ev.GetMessageId(), now); err != nil {
				return "", 0, 0, err
			}
		}
		return "", 0, 0, nil
	case mailboxv1.EventType_EVENT_TYPE_MESSAGE_RECEIVED, mailboxv1.EventType_EVENT_TYPE_MESSAGE_UPDATED:
		messageID := strings.TrimSpace(ev.GetMessageId())
		if messageID == "" {
			return "", 0, 0, nil
		}
		signals, auto, err := w.processMessage(ctx, watch, messageID, apps, now)
		return "", signals, auto, err
	default:
		return "", 0, 0, nil
	}
}

func (w *Worker) processMessage(ctx context.Context, watch *MailboxWatch, messageID string, apps []CandidateApplication, now time.Time) (int, int, error) {
	// Idempotency before fetching content or calling the model. A replay may
	// still need to self-heal a missing interview notice; dedupe makes that
	// safe.
	if existing, err := w.Store.SignalByMessage(ctx, watch.CandidateID, watch.ConnectionID, messageID); err == nil {
		if nErr := w.maybeEnqueueInterviewNotice(ctx, existing, apps, now); nErr != nil {
			logInterviewNoticeError(ctx, nErr, existing)
			return 0, 0, nErr
		}
		return 0, 0, nil
	} else if !errors.Is(err, ErrNotFound) {
		return 0, 0, err
	}
	metaResp, err := w.Mailbox.GetMessage(ctx, &mailboxv1.GetMessageRequest{MessageId: messageID, IncludeBody: false})
	if err != nil {
		if connectCodeNotFound(err) {
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("mailbox get message metadata: %w", err)
	}
	msg := metaResp.GetMessage()
	if msg == nil || msg.GetDeleted() || msg.GetDirection() == mailboxv1.MessageDirection_MESSAGE_DIRECTION_OUTBOUND {
		return 0, 0, nil
	}
	if !PotentiallyRelevant(msg.GetFromAddress(), msg.GetSubject(), msg.GetSnippet()) {
		return 0, 0, nil
	}
	body := ""
	withBody, bodyErr := w.Mailbox.GetMessage(ctx, &mailboxv1.GetMessageRequest{MessageId: messageID, IncludeBody: true})
	if bodyErr != nil {
		// The metadata already passed the gate; if the body cache/provider
		// is unavailable, retry the event rather than silently dropping a
		// likely application update.
		return 0, 0, fmt.Errorf("mailbox get message body: %w", bodyErr)
	}
	if withBody.GetMessage() != nil {
		body = withBody.GetMessage().GetBodyText()
	}
	receivedAt := now
	if msg.GetReceivedAt() != nil {
		receivedAt = msg.GetReceivedAt().AsTime().UTC()
	}
	classification, err := w.Classifier.Classify(ctx, ClassifyInput{
		ConnectionID: watch.ConnectionID,
		MessageID:    messageID,
		ThreadID:     msg.GetThreadId(),
		From:         msg.GetFromAddress(),
		Subject:      msg.GetSubject(),
		Snippet:      msg.GetSnippet(),
		Body:         body,
		ReceivedAt:   receivedAt,
		Applications: apps,
	})
	if err != nil {
		return 0, 0, err
	}
	if classification == nil || !classification.Relevant || classification.SignalKind == "" || classification.SignalKind == KindUnrelated {
		return 0, 0, nil
	}
	if classification.Confidence < w.minConfidenceForKind(classification.SignalKind) {
		return 0, 0, nil
	}
	threadLinks, err := w.Store.ThreadLinkedApplications(ctx, watch.CandidateID, watch.ConnectionID, msg.GetThreadId(), messageID)
	if err != nil {
		return 0, 0, err
	}
	link := ResolveApplicationLink(LinkInput{
		Applications:             apps,
		SenderDomain:             SenderDomain(msg.GetFromAddress()),
		ThreadID:                 msg.GetThreadId(),
		ThreadLinkedApplications: threadLinks,
		LLMApplicationID:         classification.ApplicationID,
		EmailRole:                classification.Role,
		EmailEmployer:            classification.Employer,
		Subject:                  msg.GetSubject(),
		ReceivedAt:               receivedAt,
	})
	linkedApp := link.ApplicationID
	opportunityID := link.OpportunityID
	if linkedApp != "" {
		found := false
		for i := range apps {
			if apps[i].ApplicationID == linkedApp {
				opportunityID = apps[i].OpportunityID
				found = true
				break
			}
		}
		if !found {
			linkedApp, opportunityID = "", ""
			link.Method, link.Confidence = LinkMethodNone, 0
			link.EvidenceJSON = DataJSONFor(map[string]any{"unlinked_reason": "application_not_in_tracker"})
		}
	}
	stage := classification.Stage
	if linkedApp == "" {
		stage = ""
	}
	signal := &Signal{
		ID:               xid.New().String(),
		CandidateID:      watch.CandidateID,
		ConnectionID:     watch.ConnectionID,
		MailboxMessageID: messageID,
		ThreadID:         msg.GetThreadId(),
		ApplicationID:    linkedApp,
		OpportunityID:    opportunityID,
		SignalKind:       classification.SignalKind,
		Confidence:       classification.Confidence,
		StageSuggestion:  stage,
		Employer:         classification.Employer,
		Role:             classification.Role,
		Deadline:         classification.Deadline,
		EventTime:        classification.EventTime,
		Location:         classification.Location,
		MeetingLink:      classification.MeetingLink,
		Sender:           msg.GetFromAddress(),
		SenderDomain:     SenderDomain(msg.GetFromAddress()),
		SenderVerified:   VerifiedSender(msg.GetFromAddress(), classification.Employer),
		LinkMethod:       link.Method,
		LinkConfidence:   link.Confidence,
		LinkEvidenceJSON: link.EvidenceJSON,
		Excerpt:          classification.Excerpt,
		DataJSON:         DataJSONFor(map[string]any{"classifier": "email-signal-v1"}),
		Status:           SignalStatusSuggested,
		ReceivedAt:       receivedAt,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	inserted, err := w.Store.InsertSignal(ctx, signal)
	if err != nil {
		return 0, 0, err
	}
	if !inserted {
		return 0, 0, nil
	}
	if w.maybeAutoApply(ctx, signal, apps, now) {
		if nErr := w.maybeEnqueueInterviewNotice(ctx, signal, apps, now); nErr != nil {
			logInterviewNoticeError(ctx, nErr, signal)
			return 0, 0, nErr
		}
		return 1, 1, nil
	}
	if nErr := w.maybeEnqueueInterviewNotice(ctx, signal, apps, now); nErr != nil {
		logInterviewNoticeError(ctx, nErr, signal)
		return 0, 0, nErr
	}
	w.maybeSendPrompt(ctx, signal)
	return 1, 0, nil
}

func (w *Worker) maybeAutoApply(ctx context.Context, signal *Signal, apps []CandidateApplication, now time.Time) bool {
	var app *CandidateApplication
	for i := range apps {
		if apps[i].ApplicationID == signal.ApplicationID {
			app = &apps[i]
			break
		}
	}
	applied := false
	if w.Applications != nil && signal.ApplicationID != "" && app != nil && signal.StageSuggestion != "" &&
		signal.Confidence >= w.autoApplyThreshold() && strings.TrimSpace(app.SeekerStage) == "" {
		stage := applications.SeekerStage(signal.StageSuggestion)
		if stage.Valid() {
			res, err := w.Applications.SetSeekerStage(ctx, signal.CandidateID, app.OpportunityID, applications.StageUpdate{
				Stage:   &stage,
				IfUnset: true,
			})
			if err != nil {
				if !errors.Is(err, applications.ErrNotFound) {
					util.Log(ctx).WithError(err).WithField("candidate_id", signal.CandidateID).Warn("email-insight: auto-apply stage failed")
				}
			} else if res.Updated {
				_, err = w.Store.SetSignalStatus(ctx, signal.CandidateID, signal.ID, SignalStatusConfirmed, ConfirmationAuto, now)
				if err != nil {
					util.Log(ctx).WithError(err).WithField("signal_id", signal.ID).Warn("email-insight: mark auto-applied signal failed")
				} else {
					signal.Status = SignalStatusConfirmed
					signal.ConfirmationSource = ConfirmationAuto
					confirmedAt := now
					signal.ConfirmedAt = &confirmedAt
					applied = true
				}
			}
		}
	}
	if w.Outcomes != nil && signal.ApplicationID != "" && app != nil {
		verification := applications.VerificationEmailDetected
		if applied {
			verification = applications.VerificationEmailConfirmed
		}
		if err := recordSignalOutcome(ctx, w.Outcomes, signal, app, "", verification, now); err != nil {
			util.Log(ctx).WithError(err).WithField("application_id", signal.ApplicationID).
				WithField("signal_id", signal.ID).Warn("email-insight: record outcome evidence failed")
		}
	}
	return applied
}

func connectCodeNotFound(err error) bool {
	return err != nil && connect.CodeOf(err) == connect.CodeNotFound
}
