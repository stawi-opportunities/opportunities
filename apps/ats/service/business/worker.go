package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// ListingPublisher carries one listing change (an EmployerListingV1 JSON
// body) to the catalog's queue.
type ListingPublisher interface {
	PublishListing(ctx context.Context, body []byte) error
}

// OutboxWorker drains the outbox: candidate email to service-notification,
// listing changes to the catalog queue, and seeker-visible stage changes to
// the matching outcome consumer.
type OutboxWorker struct {
	Outbox   repository.OutboxRepository
	Notify   notificationv1connect.NotificationServiceClient
	Template string
	// ApplicationTemplate is the application-status email template.
	ApplicationTemplate string
	// InviteTemplate is the workspace invitation template.
	InviteTemplate string
	// ProposedTemplate is the "pick an interview time" template.
	ProposedTemplate string
	// ApplicantTemplate tells a free post's poster of an application.
	ApplicantTemplate string
	// IntakeLinkTemplate / IntakeHelpTemplate answer a job post sent by
	// WhatsApp or SMS (the confirm link; how to write the message).
	IntakeLinkTemplate string
	IntakeHelpTemplate string
	// IntakePayTemplate sends a message post's checkout link.
	IntakePayTemplate string
	// PostExpiringTemplate tells a poster their post ends soon.
	PostExpiringTemplate string
	// Contacts resolves an email address or phone number (an invitee, a
	// job poster who wrote by SMS or WhatsApp) to its profile-service
	// contact: service-notification delivers only to a profile or contact
	// id, never to a bare address. nil leaves those messages pending.
	Contacts ContactResolver
	// Listings publishes listing changes; nil leaves them pending.
	Listings ListingPublisher
	// StageOutbox claims seeker-visible application stage changes.
	StageOutbox repository.ApplicationStageOutboxRepository
	// Stages publishes stage changes; nil leaves the stage outbox rows pending.
	Stages StagePublisher
	// Batch size per cycle.
	Batch int
	// Lease is how long a claimed row is held; zero uses OutboxLease.
	Lease time.Duration
	// RetryBase is the first retry delay after a failed delivery; it
	// doubles per attempt up to outboxRetryCap. Zero uses outboxRetryBase.
	RetryBase time.Duration
}

const (
	outboxBatch     = 10
	outboxRetryBase = 15 * time.Second
	outboxRetryCap  = 30 * time.Minute
)

// OutboxDrainSummary is the bounded result of one outbox drain pass. The
// Trustage-scheduled POST /_admin/outbox/drain endpoint returns it as JSON;
// claiming a row counts it in Claimed whether it was sent, failed or skipped
// because another drain reclaimed its lease first.
type OutboxDrainSummary struct {
	NotificationsClaimed int `json:"notifications_claimed"`
	NotificationsSent    int `json:"notifications_sent"`
	NotificationsFailed  int `json:"notifications_failed"`
	NotificationsSkipped int `json:"notifications_skipped"`
	StagesClaimed        int `json:"stages_claimed"`
	StagesSent           int `json:"stages_sent"`
	StagesFailed         int `json:"stages_failed"`
	StagesSkipped        int `json:"stages_skipped"`
}

// RunOnce runs one bounded drain pass: up to Batch notification outbox rows
// and Batch seeker-visible stage-outbox rows. It is called by the
// Trustage-scheduled admin endpoint, so overlapping or retried runs are safe
// through the outbox leases and dedupe keys. A claim failure is returned so
// the endpoint answers 502 for Trustage to retry; per-row delivery failures
// are recorded (retried after backoff) and counted in the summary without
// failing the whole pass.
func (w *OutboxWorker) RunOnce(ctx context.Context) (OutboxDrainSummary, error) {
	var sum OutboxDrainSummary
	if w == nil || (w.Outbox == nil && w.StageOutbox == nil) {
		return sum, nil
	}
	batch := w.Batch
	if batch <= 0 {
		batch = outboxBatch
	}
	lease := w.Lease
	if lease <= 0 {
		lease = OutboxLease
	}
	// The outbox holds every tenant's rows; the drain runs without claims.
	ctx = repository.SystemScope(ctx, "notification outbox drain")
	var errs []error
	notifications, err := w.drainNotifications(ctx, batch, lease)
	sum.applyNotifications(notifications)
	if err != nil {
		errs = append(errs, err)
	}
	stages, err := w.drainStages(ctx, batch, lease)
	sum.applyStages(stages)
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return sum, errors.Join(errs...)
	}
	return sum, nil
}

type outboxPassSummary struct {
	claimed int
	sent    int
	failed  int
	skipped int
}

func (s *OutboxDrainSummary) applyNotifications(p outboxPassSummary) {
	s.NotificationsClaimed = p.claimed
	s.NotificationsSent = p.sent
	s.NotificationsFailed = p.failed
	s.NotificationsSkipped = p.skipped
}

func (s *OutboxDrainSummary) applyStages(p outboxPassSummary) {
	s.StagesClaimed = p.claimed
	s.StagesSent = p.sent
	s.StagesFailed = p.failed
	s.StagesSkipped = p.skipped
}

func (w *OutboxWorker) drainNotifications(ctx context.Context, batch int, lease time.Duration) (outboxPassSummary, error) {
	var sum outboxPassSummary
	if w.Outbox == nil {
		return sum, nil
	}
	rows, err := w.Outbox.Claim(ctx, batch, lease)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("ats: outbox claim")
		return sum, fmt.Errorf("ats: claim notification outbox: %w", err)
	}
	sum.claimed = len(rows)
	for _, msg := range rows {
		log := util.Log(ctx).WithField("outbox_id", msg.ID).WithField("attempts", msg.Attempts)
		// The claim covers the batch, delivery is per row: renew this row's
		// lease right before sending it. If it lapsed and another drain
		// reclaimed the row, that drain sends it, not this one.
		if err := w.Outbox.Renew(ctx, msg.ID, msg.ClaimToken, lease); err != nil {
			log.WithError(err).Debug("ats: outbox row reclaimed by another sender; skipped")
			sum.skipped++
			continue
		}
		if err := w.deliver(ctx, msg); err != nil {
			log.WithError(err).Warn("ats: outbox deliver failed")
			retry := retryDelay(w.RetryBase, msg.Attempts)
			if markErr := w.Outbox.MarkFailed(ctx, msg.ID, msg.ClaimToken, retry); markErr != nil {
				log.WithError(markErr).Warn("ats: outbox mark failed")
			}
			sum.failed++
			continue
		}
		if err := w.Outbox.MarkSent(ctx, msg.ID, msg.ClaimToken); err != nil {
			log.WithError(err).Warn("ats: outbox mark sent")
			sum.failed++
			continue
		}
		sum.sent++
	}
	return sum, nil
}

func (w *OutboxWorker) drainStages(ctx context.Context, batch int, lease time.Duration) (outboxPassSummary, error) {
	var sum outboxPassSummary
	if w.StageOutbox == nil || w.Stages == nil {
		// Leave rows pending until a publisher is configured.
		return sum, nil
	}
	rows, err := w.StageOutbox.Claim(ctx, batch, lease)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("ats: stage outbox claim")
		return sum, fmt.Errorf("ats: claim stage outbox: %w", err)
	}
	sum.claimed = len(rows)
	for _, msg := range rows {
		log := util.Log(ctx).WithField("stage_outbox_id", msg.ID).WithField("application_id", msg.ApplicationID).
			WithField("revision", msg.Revision).WithField("attempts", msg.Attempts)
		if err := w.StageOutbox.Renew(ctx, msg.ID, msg.ClaimToken, lease); err != nil {
			log.WithError(err).Debug("ats: stage outbox row reclaimed by another sender; skipped")
			sum.skipped++
			continue
		}
		if err := w.Stages.PublishApplicationStage(ctx, []byte(msg.PayloadJSON)); err != nil {
			log.WithError(err).Warn("ats: stage outbox publish failed")
			retry := retryDelay(w.RetryBase, msg.Attempts)
			if markErr := w.StageOutbox.MarkFailed(ctx, msg.ID, msg.ClaimToken, retry); markErr != nil {
				log.WithError(markErr).Warn("ats: stage outbox mark failed")
			}
			sum.failed++
			continue
		}
		if err := w.StageOutbox.MarkSent(ctx, msg.ID, msg.ClaimToken); err != nil {
			log.WithError(err).Warn("ats: stage outbox mark sent")
			sum.failed++
			continue
		}
		sum.sent++
	}
	return sum, nil
}

// retryDelay is the backoff before the next attempt of a failed delivery.
func retryDelay(base time.Duration, attempts int) time.Duration {
	if base <= 0 {
		base = outboxRetryBase
	}
	return leasedoutbox.Backoff(base, outboxRetryCap, attempts)
}

func (w *OutboxWorker) deliver(ctx context.Context, msg *models.OutboxMessage) error {
	if msg == nil {
		return nil
	}
	if msg.Kind == models.OutboxKindListing {
		if w.Listings == nil {
			// Leave it pending: marking it sent would drop the change.
			return errListingsUnavailable
		}
		return w.Listings.PublishListing(ctx, []byte(msg.PayloadJSON))
	}
	if w.Notify == nil {
		// No client configured: leave pending so a future deploy can drain.
		// Returning nil would mark sent and drop the intent.
		return errNotifyUnavailable
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(msg.PayloadJSON), &payload); err != nil {
		return err
	}
	var out notify.Message
	switch msg.Kind {
	case models.OutboxKindApplicationUpdated:
		out = applicationMessage(w.ApplicationTemplate, msg.ID, payload)
	case models.OutboxKindWorkspaceInvite:
		out = inviteMessage(w.InviteTemplate, msg.ID, payload)
	case models.OutboxKindInterviewProposed:
		out = proposedMessage(w.ProposedTemplate, msg.ID, payload)
	case models.OutboxKindApplicantNew:
		out = applicantMessage(w.ApplicantTemplate, msg.ID, payload)
	case models.OutboxKindPostIntakeReply:
		out = intakeReplyMessage(w.IntakeLinkTemplate, w.IntakeHelpTemplate, w.IntakePayTemplate, msg.ID, payload)
	case models.OutboxKindPostExpiring:
		out = postExpiringNotice(w.PostExpiringTemplate, msg.ID, payload)
	default:
		out = interviewMessage(w.Template, msg.ID, payload)
	}
	out, err := w.recipient(ctx, out)
	if err != nil {
		reason := telemetry.RecipientLookupFailed
		switch {
		case errors.Is(err, errNoAddress):
			reason = telemetry.RecipientNoAddress
		case errors.Is(err, errContactsUnavailable):
			reason = telemetry.RecipientNoResolver
		}
		telemetry.RecordATSRecipientUnresolved(msg.Kind, reason)
		util.Log(ctx).WithError(err).WithField("outbox_id", msg.ID).WithField("kind", msg.Kind).
			WithField("reason", reason).Error("ats: message not sent: no profile or contact to send it to")
		if errors.Is(err, errNoAddress) {
			// No retry can find a recipient the message does not name.
			return nil
		}
		return err
	}
	return notify.Send(ctx, w.Notify, out)
}

// recipient is out addressed to a profile or a profile-service contact,
// the only recipients service-notification delivers to: an email address
// or phone number is replaced by its contact's id. The address is personal
// data: it is never logged.
func (w *OutboxWorker) recipient(ctx context.Context, out notify.Message) (notify.Message, error) {
	if out.ProfileID != "" || out.ContactID != "" {
		return out, nil
	}
	detail := strings.TrimSpace(out.Email)
	if detail == "" {
		detail = strings.TrimSpace(out.Phone)
	}
	if detail == "" {
		return out, errNoAddress
	}
	if w.Contacts == nil {
		return out, errContactsUnavailable
	}
	id, err := w.Contacts.ContactID(ctx, detail)
	if err != nil {
		return out, err
	}
	out.ContactID, out.Email, out.Phone = id, "", ""
	return out, nil
}

var (
	errNoAddress           = errors.New("ats: the message names no recipient")
	errContactsUnavailable = errors.New("ats: no contact resolver configured")
)

type notifyUnavailableError struct{}

func (notifyUnavailableError) Error() string { return "ats: notification client not configured" }

var errNotifyUnavailable = notifyUnavailableError{}

var errListingsUnavailable = errors.New("ats: listing queue not configured")
