// Package notify queues outbound messages through service-notification using
// the same constructs as service-profile (and other antinvestor services):
//
//	notificationv1connect.NotificationServiceClient
//	notificationv1.Notification{ Template, Payload, Recipient ContactLink, OutBound, AutoRelease }
//	connection.NewServiceClient(..., servicecatalog.ServiceNotification, ...)
//
// Callers supply a template name (usually from config MessageTemplate*) and a
// variables map; this package does not invent product-specific notifier APIs.
package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Default template names (override via MESSAGE_TEMPLATE_* env, same pattern as
// profile's MESSAGE_TEMPLATE_CONTACT_VERIFICATION).
const (
	DefaultTemplateMatchesReady = "template.opportunities.matches.ready"
	// DefaultTemplateMatchesFree is the free-tier match alert: the unlocked
	// matches plus a teaser count of the locked ones and an upgrade link.
	DefaultTemplateMatchesFree      = "template.opportunities.matches.free"
	DefaultTemplateMatchesDigest    = "template.opportunities.matches.digest"
	DefaultTemplateWeeklyJobsDigest = "template.opportunities.weekly_jobs.digest"
	DefaultTemplateCVStaleNudge     = "template.opportunities.cv.stale_nudge"
	// DefaultTemplateATSReport is the paid $2 CV ATS report email template.
	DefaultTemplateATSReport = "template.opportunities.cv.ats_report"
	// DefaultTemplateATSInterviewScheduled is sent by the ATS when an
	// interview is booked (apps/ats MESSAGE_TEMPLATE_ATS_INTERVIEW_SCHEDULED).
	DefaultTemplateATSInterviewScheduled = "template.opportunities.ats.interview.scheduled"
	// DefaultTemplatePassEndingSoon / DefaultTemplatePassEnded are the
	// one-month pass reminder and expiry emails.
	DefaultTemplatePassEndingSoon = "template.opportunities.pass.ending_soon"
	DefaultTemplatePassEnded      = "template.opportunities.pass.ended"
	// DefaultTemplateRenewalDue is a monthly subscription's "renewal due"
	// notice with the renewal invoice's pay link.
	DefaultTemplateRenewalDue = "template.opportunities.renewal.due"
	// DefaultTemplateATSInterviewProposed asks a candidate to pick a time
	// for an interview an employer proposed
	// (apps/ats MESSAGE_TEMPLATE_ATS_INTERVIEW_PROPOSED).
	DefaultTemplateATSInterviewProposed = "template.opportunities.ats.interview.proposed"
	// DefaultTemplateATSApplicantNew tells a free post's poster that a
	// seeker applied (apps/ats MESSAGE_TEMPLATE_ATS_APPLICANT_NEW).
	DefaultTemplateATSApplicantNew = "template.opportunities.ats.applicant.new"
	// DefaultTemplateATSWorkspaceInvite is the Hire workspace invitation
	// (apps/ats MESSAGE_TEMPLATE_ATS_WORKSPACE_INVITE).
	DefaultTemplateATSWorkspaceInvite = "template.opportunities.ats.workspace.invite"
	// DefaultTemplateATSApplicationUpdated is sent by the ATS to a candidate
	// when an application is received, rejected or hired
	// (apps/ats MESSAGE_TEMPLATE_ATS_APPLICATION_UPDATED).
	DefaultTemplateATSApplicationUpdated = "template.opportunities.ats.application.updated"
	// DefaultTemplateReminderDue is the candidate-requested follow-up reminder
	// delivered by Stawi CV's reminder outbox.
	DefaultTemplateReminderDue = "template.opportunities.reminder.due"
	// DefaultTemplateInterviewReminder is the timezone-aware pre-interview
	// reminder (at most two per interview).
	DefaultTemplateInterviewReminder = "template.opportunities.interview.reminder"
	// DefaultTemplateInterviewInvite tells a candidate an interview invitation
	// was detected in their connected email.
	DefaultTemplateInterviewInvite = "template.opportunities.interview.invite"
	// DefaultTemplateJobClosed tells a candidate a tracked active job closed.
	DefaultTemplateJobClosed = "template.opportunities.job.closed"
	// DefaultTemplateDeadlineReminder reminds a candidate about a real
	// application deadline they opted into hearing about.
	DefaultTemplateDeadlineReminder = "template.opportunities.deadline.reminder"
	// DefaultTemplateHearBackPrompt is the one-time "did you hear back?"
	// prompt when neither an ATS event nor an email signal arrived.
	DefaultTemplateHearBackPrompt = "template.opportunities.application.hear_back"
)

// Message is one templated outbound notification — same fields profile uses
// when building notificationv1.Notification for ContactVerificationQueue.
type Message struct {
	// ID optional notification id. Set it to a stable per-intent id (an
	// outbox row id, an xid) so a repeated delivery of the same intent is
	// stored once: service-notification uses it as the notification's key
	// and skips a duplicate.
	ID string
	// Template is the service-notification template name/id.
	Template string
	// Email is the address of a recipient who may have no profile yet (an
	// invite). service-notification does not deliver to a bare address
	// (ContactLink.Detail): the sender resolves it to its profile-service
	// contact and sets ContactID; Send refuses a message with only Email.
	Email string
	// Phone is a phone number (E.164) to reply to, resolved to ContactID
	// like Email before Send.
	Phone string
	// Channel restricts delivery to one channel ("whatsapp", "sms"). A
	// reply to a message someone sent sets it (the channel that message came
	// in on, e.g. the ATS post-intake replies). Otherwise it is empty, and
	// service-notification picks the channel from the recipient's contact
	// (WhatsApp for a phone, email for an email address), except where a
	// message must never go out as free-form WhatsApp: "sms" keeps a phone
	// contact on SMS, while an email contact (which cannot take SMS) still
	// gets email (the post review notices, pkg/postreview).
	Channel string
	// ProfileID is the recipient profile (ContactLink.ProfileId). Required
	// unless ContactID is set.
	// Notify resolves delivery via the person profile's attached contacts only
	// — not CV-derived standalone contact_ids.
	ProfileID string
	// ContactID is ContactLink.ContactId: with ProfileID, the profile's
	// contact to use; alone, a profile-service contact that may have no
	// profile (a message sender service-notification resolved), never a CV
	// standalone id.
	ContactID string
	// Language optional preferred language code. Send asks
	// service-notification for it only where the template is defined in
	// it, else English (ResolveLanguage).
	Language string
	// Variables become Notification.Payload (template placeholders).
	Variables map[string]any
	// Priority defaults to PRIORITY_LOW when unset (zero value is HIGH in the
	// enum, so callers should set explicitly when needed).
	Priority notificationv1.PRIORITY
	// PrioritySet when true uses Priority; when false defaults to LOW.
	PrioritySet bool
}

// ErrNoContact refuses a message addressed only by email address or phone
// number: service-notification delivers to a profile or a profile-service
// contact id, never to a bare address. Resolve the address's contact first.
var ErrNoContact = errors.New("notify: recipient has no profile or contact id; resolve the email or phone to its contact first")

// Send queues msg via NotificationService.Send. Mirrors profile's
// ContactVerificationQueue.Execute send path: build Notification, Send,
// drain stream. Returns error on client/RPC failure (callers may log and continue).
func Send(ctx context.Context, cli notificationv1connect.NotificationServiceClient, msg Message) error {
	log := util.Log(ctx).WithField("template", msg.Template).WithField("profile_id", msg.ProfileID)
	if cli == nil {
		return fmt.Errorf("notify: notification client is nil")
	}
	if msg.Template == "" {
		return fmt.Errorf("notify: template required")
	}
	if msg.ProfileID == "" && msg.ContactID == "" {
		if msg.Email != "" || msg.Phone != "" {
			// service-notification would accept it and never send it
			// ("recipient contact id is empty").
			return ErrNoContact
		}
		return fmt.Errorf("notify: profile_id or contact_id required")
	}

	vars := msg.Variables
	if vars == nil {
		vars = map[string]any{}
	}
	payload, err := structpb.NewStruct(vars)
	if err != nil {
		return fmt.Errorf("notify: payload: %w", err)
	}

	priority := notificationv1.PRIORITY_LOW
	if msg.PrioritySet {
		priority = msg.Priority
	}

	// Same recipient shape as profile contact verification.
	recipient := &commonv1.ContactLink{
		ProfileType: "Profile",
		ProfileId:   msg.ProfileID,
		ContactId:   msg.ContactID,
	}
	if msg.ProfileID == "" {
		// A profile-service contact with no profile (yet): service-notification
		// resolves it to the address.
		recipient = &commonv1.ContactLink{ContactId: msg.ContactID}
	}

	n := &notificationv1.Notification{
		Id:          msg.ID,
		Recipient:   recipient,
		Payload:     payload,
		Language:    ResolveLanguage(msg.Template, msg.Language),
		Template:    msg.Template,
		Type:        msg.Channel,
		OutBound:    true,
		AutoRelease: true,
		Priority:    priority,
	}

	req := &notificationv1.SendRequest{
		Data: []*notificationv1.Notification{n},
	}
	resp, err := cli.Send(ctx, req)
	if errors.Is(err, ErrNoAllowedChannel) {
		// The recipient's channel choice rules every channel out: done,
		// nothing to retry.
		log.Info("notify: not sent: no channel the recipient allows")
		return nil
	}
	if err != nil {
		log.WithError(err).Error("notify: NotificationService.Send failed")
		return err
	}
	if resp == (notificationv1connect.NotificationServiceSendClientStream{}) {
		// Only test doubles return no stream; nothing was confirmed.
		log.Warn("notify: NotificationService.Send returned no stream")
		return nil
	}
	items := 0
	for {
		msg, rerr := resp.Receive()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			// The RPC outcome (e.g. Unauthenticated, PermissionDenied)
			// arrives on the stream.
			_ = resp.Close()
			log.WithError(rerr).Error("notify: NotificationService.Send rejected")
			return rerr
		}
		for _, st := range msg.GetData() {
			items++
			if rejected(st) {
				_ = resp.Close()
				err := fmt.Errorf("notify: notification %s not queued (state %s, status %s)",
					st.GetId(), st.GetState(), st.GetStatus())
				log.WithError(err).Error("notify: NotificationService.Send rejected an item")
				return err
			}
		}
	}
	// The send was accepted: a failing Close must not make the caller
	// retry, which would deliver the message twice.
	if closeErr := resp.Close(); closeErr != nil {
		log.WithError(closeErr).Warn("notify: close Send stream after an accepted send")
	}
	if items == 0 {
		log.Warn("notify: NotificationService.Send accepted the request but reported no item status")
		return nil
	}
	log.WithField("items", items).Debug("notify: queued via service-notification")
	return nil
}

// rejected reports whether service-notification did not take an item.
func rejected(st *commonv1.StatusResponse) bool {
	return st.GetStatus() == commonv1.STATUS_FAILED || st.GetState() == commonv1.STATE_DELETED
}

// ProfileID resolves the platform profile id for a candidate row.
// Falls back to candidateID when the row is missing or profile_id is empty
// (same COALESCE pattern used elsewhere for recipient binding).
func ProfileID(ctx context.Context, db *sql.DB, candidateID string) string {
	if candidateID == "" {
		return ""
	}
	if db == nil {
		return candidateID
	}
	var id string
	err := db.QueryRowContext(ctx,
		`SELECT COALESCE(NULLIF(profile_id,''), id) FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick,
		candidateID,
	).Scan(&id)
	if err != nil || id == "" {
		return candidateID
	}
	return id
}

// OrDefault returns template if non-empty, otherwise def.
func OrDefault(template, def string) string {
	if template != "" {
		return template
	}
	return def
}
