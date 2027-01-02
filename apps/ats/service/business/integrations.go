package business

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// MatchingTalent is the consented Stawi CV talent pool (apps/matching).
type MatchingTalent interface {
	// ListForJob returns candidates who opted in to employer discovery,
	// ranked for the job text.
	ListForJob(ctx context.Context, tenantID, partitionID, jobID, title, description string, limit int) ([]models.TalentHit, error)
	// ConsentedAt is when the profile opted in to employer discovery, or
	// nil when it has not (or withdrew).
	ConsentedAt(ctx context.Context, profileID string) (*time.Time, error)
}

// EmployerStanding is an employer workspace's moderation history in the
// public catalog: confirmed scam flags and listings removed by a moderator.
// It is used by the deterministic employer verification checks.
type EmployerStanding struct {
	ConfirmedScamFlags int
	RemovedListings    int
}

// EmployerStandingReader reads an employer workspace's catalog standing by
// its tenancy partition.
type EmployerStandingReader interface {
	EmployerStanding(ctx context.Context, tenantID, partitionID string) (EmployerStanding, error)
}

// CatalogListings answers whether a listing is on the public board now.
// The ATS asks before taking an application to a free post: the catalog
// holds a first post for review and moderators remove posts there, and
// neither state flows back to the ATS job.
type CatalogListings interface {
	ListingLive(ctx context.Context, canonicalID string) (bool, error)
}

// BillingEmitter charges results on hire.
type BillingEmitter interface {
	EmitHire(ctx context.Context, outcome *models.HireOutcome) (billingRef string, err error)
}

// Notifier delivers candidate email (via service-notification).
type Notifier interface {
	EnqueueInterviewScheduled(ctx context.Context, interview *models.Interview, application *models.Application, job *models.Job) error
	// EnqueueApplicationUpdate records an application-status email
	// (received, rejected, hired) for the outbox to deliver.
	EnqueueApplicationUpdate(ctx context.Context, application *models.Application, job *models.Job, status string) error
	// WorkspaceInviteMessage is the outbox row of the invitation email to
	// inv.Email; the caller stores it with the invite, in one transaction.
	WorkspaceInviteMessage(inv *models.WorkspaceInvite, workspaceName, inviteURL string) (*models.OutboxMessage, error)
	// EnqueueInterviewProposed records the "pick a time" email to the
	// candidate of a newly proposed interview.
	EnqueueInterviewProposed(ctx context.Context, interview *models.Interview, application *models.Application, job *models.Job) error
	// EnqueueApplicantNew tells a free post's poster that someone applied,
	// with a link to the applicants in Hire (workspaceID: the poster's
	// personal workspace).
	EnqueueApplicantNew(ctx context.Context, posterProfileID, workspaceID string, application *models.Application, job *models.Job) error
}

// AIAssistant provides recruiter assist.
type AIAssistant interface {
	ScreenSummary(ctx context.Context, job *models.Job, application *models.Application) (string, error)
	SuggestDurationMin(ctx context.Context, job *models.Job) (int, error)
}

// ApplicantPortfolios reads an applicant's "My work" (photos, past work,
// links) from opportunities-matching. The caller has already checked the
// applicant shared their profile with this employer.
type ApplicantPortfolios interface {
	Portfolio(ctx context.Context, profileID string) (*models.Portfolio, error)
}

// EmptyPortfolios has no portfolios (no matching service configured).
type EmptyPortfolios struct{}

func (EmptyPortfolios) Portfolio(context.Context, string) (*models.Portfolio, error) {
	return &models.Portfolio{}, nil
}

// EmptyTalent is an empty talent pool (no matching service configured).
type EmptyTalent struct{}

func (EmptyTalent) ListForJob(context.Context, string, string, string, string, string, int) ([]models.TalentHit, error) {
	return nil, nil
}

func (EmptyTalent) ConsentedAt(context.Context, string) (*time.Time, error) { return nil, nil }

// LedgerBillingEmitter records a durable billing ref for results-based hire charges.
type LedgerBillingEmitter struct {
	// Prefix for human-readable refs (e.g. "hire").
	Prefix string
}

func (e LedgerBillingEmitter) EmitHire(_ context.Context, outcome *models.HireOutcome) (string, error) {
	if outcome == nil {
		return "", fmt.Errorf("ats: nil hire outcome")
	}
	prefix := e.Prefix
	if prefix == "" {
		prefix = "hire"
	}
	// Durable, deterministic, idempotent billing reference for finance reconciliation.
	return fmt.Sprintf("%s_%s_%s", prefix, outcome.JobID, outcome.ApplicationID), nil
}

// NotificationNotifier enqueues interview.scheduled to outbox and optionally sends immediately.
type NotificationNotifier struct {
	Outbox   repository.OutboxRepository
	Notify   notificationv1connect.NotificationServiceClient
	Template string
	// ApplicationTemplate is the application-status template.
	ApplicationTemplate string
	// InviteTemplate is the workspace invitation template.
	InviteTemplate string
	// SiteBaseURL for deep links in email templates.
	SiteBaseURL string
	// RetryBase is the delay before the outbox worker retries a failed
	// immediate send; zero uses the worker's default.
	RetryBase time.Duration
}

func (n NotificationNotifier) EnqueueInterviewScheduled(
	ctx context.Context,
	interview *models.Interview,
	application *models.Application,
	job *models.Job,
) error {
	if interview == nil || application == nil {
		return nil
	}
	jobTitle := ""
	if job != nil {
		jobTitle = job.Title
	}
	ics := models.BuildICS(interview, jobTitle, application.ProfileID, "")
	payload := map[string]any{
		"interview_id":   interview.ID,
		"application_id": application.ID,
		"profile_id":     application.ProfileID,
		"job_id":         application.JobID,
		"job_title":      jobTitle,
		"slot_start":     "",
		"slot_end":       "",
		"ics":            ics,
		"book_url":       "",
		"location":       interview.Location,
		"video_url":      interview.VideoURL,
		"employer_name":  "",
	}
	if job != nil {
		payload["employer_name"] = job.EmployerName
		// The seeker's country, for showing them the time in its zone: the
		// job's (seekers apply to local work); the ATS holds no seeker zone.
		payload["country"] = locale.LocationCountry(job.Location)
	}
	if interview.SlotStart != nil {
		payload["slot_start"] = interview.SlotStart.UTC().Format(time.RFC3339)
	}
	if interview.SlotEnd != nil {
		payload["slot_end"] = interview.SlotEnd.UTC().Format(time.RFC3339)
	}
	if n.SiteBaseURL != "" {
		// The candidate's applications on their dashboard (the interview
		// details and the invite are in the email itself).
		payload["book_url"] = InterviewsURL(n.SiteBaseURL)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("ats: encode interview notification: %w", err)
	}
	sendNow := n.Notify != nil && application.ProfileID != ""
	if n.Outbox == nil {
		if sendNow {
			if err := notify.Send(ctx, n.Notify, interviewMessage(n.Template, "", payload)); err != nil {
				util.Log(ctx).WithError(err).WithField("interview_id", interview.ID).
					Warn("ats: interview notify send failed (no outbox configured)")
			}
		}
		return nil
	}
	// The outbox row is the durable intent. When it can send now, the booking
	// creates the row already leased to itself, so a concurrent drain (this
	// pod or another during a rollout) skips it; the drain retries whatever
	// this send does not close. The row id is chosen up front: it is also
	// the notification id, so any repeat delivery of the intent is stored
	// once by service-notification.
	row := &models.OutboxMessage{
		Kind:           models.OutboxKindInterviewScheduled,
		PayloadJSON:    string(raw),
		IdempotencyKey: "interview.scheduled:" + interview.ID,
		Status:         models.OutboxPending,
	}
	row.ID = util.IDString()
	log := util.Log(ctx).WithField("interview_id", interview.ID).WithField("outbox_id", row.ID)
	if !sendNow {
		if err := n.Outbox.Create(ctx, row); err != nil && !data.ErrorIsDuplicateKey(err) {
			log.WithError(err).Warn("ats: interview notification intent not recorded")
		}
		return nil
	}
	createErr := n.Outbox.CreateClaimed(ctx, row, OutboxLease)
	if data.ErrorIsDuplicateKey(createErr) {
		// The intent already exists (a re-delivered booking): its row is the
		// drain's to deliver, so do not send a second time here.
		log.Debug("ats: interview notification intent exists; left to the outbox worker")
		return nil
	}
	sendErr := notify.Send(ctx, n.Notify, interviewMessage(n.Template, row.ID, payload))
	if sendErr != nil {
		log.WithError(sendErr).Warn("ats: interview notify send failed; the outbox worker retries")
	}
	if createErr != nil {
		// The row could not be written (transient): the email was still
		// attempted. Record the intent now, sent or pending for the drain.
		log.WithError(createErr).Warn("ats: interview notification intent not recorded before send")
		row.ClaimToken, row.LeaseUntil, row.Attempts = "", nil, 1
		row.Status = models.OutboxSent
		if sendErr != nil {
			row.Status = models.OutboxPending
		}
		if err := n.Outbox.Create(ctx, row); err != nil && !data.ErrorIsDuplicateKey(err) {
			log.WithError(err).Error("ats: interview notification intent not recorded")
		}
		return nil
	}
	if sendErr != nil {
		if markErr := n.Outbox.MarkFailed(ctx, row.ID, row.ClaimToken, retryDelay(n.RetryBase, 1)); markErr != nil {
			log.WithError(markErr).Warn("ats: interview notification not released for retry; the lease expiry does it")
		}
		return nil
	}
	if err := n.Outbox.MarkSent(ctx, row.ID, row.ClaimToken); err != nil {
		log.WithError(err).Warn("ats: interview notification sent but outbox row not closed")
	}
	return nil
}

// InterviewsURL is the candidate's interviews page in Hire, where they see
// and book the times an employer offers (no company workspace needed).
func InterviewsURL(siteBaseURL string) string {
	return strings.TrimRight(siteBaseURL, "/") + "/ats/interviews/"
}

// ApplicationsURL is the candidate's applications page on the site.
func ApplicationsURL(siteBaseURL string) string {
	return strings.TrimRight(siteBaseURL, "/") + "/dashboard/#applications"
}

// EnqueueApplicationUpdate records the email as an outbox row; the drain
// delivers it. The key makes a repeated change (a retried request) one row.
func (n NotificationNotifier) EnqueueApplicationUpdate(ctx context.Context, a *models.Application, job *models.Job, status string) error {
	if a == nil || a.ProfileID == "" || n.Outbox == nil {
		return nil
	}
	payload := map[string]any{
		"application_id": a.ID, "profile_id": a.ProfileID, "job_id": a.JobID,
		"status": status, "job_title": "", "employer_name": "", "applications_url": "",
	}
	if job != nil {
		payload["job_title"] = job.Title
		payload["employer_name"] = job.EmployerName
	}
	if n.SiteBaseURL != "" {
		payload["applications_url"] = ApplicationsURL(n.SiteBaseURL)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("ats: encode application update: %w", err)
	}
	row := &models.OutboxMessage{
		Kind: models.OutboxKindApplicationUpdated, PayloadJSON: string(raw), Status: models.OutboxPending,
		IdempotencyKey: "application." + status + ":" + a.ID,
	}
	row.TenantID, row.PartitionID = a.TenantID, a.PartitionID
	if err := n.Outbox.CreateFor(ctx, row); err != nil && !data.ErrorIsDuplicateKey(err) {
		return err
	}
	return nil
}

// ApplicantsURL is a job's applicants in Stawi CV Hire, in workspace.
func ApplicantsURL(siteBaseURL, workspaceID, jobID string) string {
	return strings.TrimRight(siteBaseURL, "/") + "/ats/pipeline/?job=" + url.QueryEscape(jobID) +
		"&workspace=" + url.QueryEscape(workspaceID)
}

// EnqueueApplicantNew records the "new applicant" message to a post's
// poster (by profile: service-notification delivers it by email, or SMS
// or WhatsApp for a phone-only account). One per application.
func (n NotificationNotifier) EnqueueApplicantNew(ctx context.Context, posterProfileID, workspaceID string, a *models.Application, job *models.Job) error {
	if a == nil || posterProfileID == "" || n.Outbox == nil {
		return nil
	}
	payload := map[string]any{
		"application_id": a.ID, "profile_id": posterProfileID, "job_id": a.JobID,
		"job_title": "", "applicants_url": "",
	}
	if job != nil && strings.TrimSpace(job.Title) != "" {
		payload["job_title"] = job.Title
	} else {
		// The WhatsApp template's {{1}}: never empty, or Meta refuses the message.
		payload["job_title"] = "your job post"
	}
	if n.SiteBaseURL != "" && workspaceID != "" {
		payload["applicants_url"] = ApplicantsURL(n.SiteBaseURL, workspaceID, a.JobID)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("ats: encode applicant notice: %w", err)
	}
	row := &models.OutboxMessage{
		Kind: models.OutboxKindApplicantNew, PayloadJSON: string(raw), Status: models.OutboxPending,
		IdempotencyKey: "applicant.new:" + a.ID,
	}
	row.TenantID, row.PartitionID = a.TenantID, a.PartitionID
	if err := n.Outbox.CreateFor(ctx, row); err != nil && !data.ErrorIsDuplicateKey(err) {
		return err
	}
	return nil
}

// WorkspaceInviteMessage is the invitation email's outbox row (delivered
// by the outbox drain, to the address: the invitee may have no profile
// yet). The invite's id must be set.
func (NotificationNotifier) WorkspaceInviteMessage(inv *models.WorkspaceInvite, workspaceName, inviteURL string) (*models.OutboxMessage, error) {
	if inv == nil || inv.ID == "" {
		return nil, fmt.Errorf("%w: invite id required", models.ErrInvalid)
	}
	raw, err := json.Marshal(map[string]any{
		"email": inv.Email, "workspace_name": workspaceName, "role": inv.Role,
		"invite_url": inviteURL, "expires_at": inv.ExpiresAt.UTC().Format("2 Jan 2006"),
	})
	if err != nil {
		return nil, fmt.Errorf("ats: encode invite: %w", err)
	}
	return &models.OutboxMessage{
		Kind: models.OutboxKindWorkspaceInvite, PayloadJSON: string(raw), Status: models.OutboxPending,
		IdempotencyKey: "workspace.invite:" + inv.ID,
	}, nil
}

// EnqueueInterviewProposed records the "pick a time" email (delivered by
// the outbox drain, under the Stawi CV partition like all candidate mail).
func (n NotificationNotifier) EnqueueInterviewProposed(ctx context.Context, iv *models.Interview, a *models.Application, job *models.Job) error {
	if iv == nil || a == nil || a.ProfileID == "" || n.Outbox == nil {
		return nil
	}
	payload := map[string]any{
		"interview_id": iv.ID, "application_id": a.ID, "profile_id": a.ProfileID,
		"duration_min": iv.DurationMin, "job_title": "", "employer_name": "", "book_url": "",
	}
	if job != nil {
		payload["job_title"] = job.Title
		payload["employer_name"] = job.EmployerName
	}
	if n.SiteBaseURL != "" {
		payload["book_url"] = InterviewsURL(n.SiteBaseURL)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("ats: encode interview proposal: %w", err)
	}
	row := &models.OutboxMessage{
		Kind: models.OutboxKindInterviewProposed, PayloadJSON: string(raw), Status: models.OutboxPending,
		IdempotencyKey: "interview.proposed:" + iv.ID,
	}
	row.TenantID, row.PartitionID = iv.TenantID, iv.PartitionID
	if err := n.Outbox.CreateFor(ctx, row); err != nil && !data.ErrorIsDuplicateKey(err) {
		return err
	}
	return nil
}

// proposedMessage builds the "pick a time" email from its outbox payload.
func proposedMessage(template, id string, payload map[string]any) notify.Message {
	profileID, _ := payload["profile_id"].(string)
	return notify.Message{
		ID:        id,
		Template:  notify.OrDefault(template, notify.DefaultTemplateATSInterviewProposed),
		ProfileID: profileID,
		Variables: withWhatsAppParams(payload),
	}
}

// inviteMessage builds the invitation from its outbox payload.
func inviteMessage(template, id string, payload map[string]any) notify.Message {
	email, _ := payload["email"].(string)
	// The invite link is a credential: it is in the variables, never logged.
	return notify.Message{
		ID:        id,
		Template:  notify.OrDefault(template, notify.DefaultTemplateATSWorkspaceInvite),
		Email:     email,
		Variables: payload,
	}
}

// OutboxLease is how long one sender holds an outbox row; a sender that dies
// mid-send loses it after this and the next drain retries the row. It is well
// above the notification client's request timeout.
const OutboxLease = 2 * time.Minute

// applicationMessage builds the application-status notification.
func applicationMessage(template, id string, payload map[string]any) notify.Message {
	profileID, _ := payload["profile_id"].(string)
	return notify.Message{
		ID:        id,
		Template:  notify.OrDefault(template, notify.DefaultTemplateATSApplicationUpdated),
		ProfileID: profileID,
		Variables: withWhatsAppParams(payload),
	}
}

// interviewMessage builds the interview.scheduled notification from the
// outbox payload, so the immediate send and the outbox worker deliver the
// same message. id is the outbox row id: service-notification stores the
// notification under it, so a repeated delivery of the same row is dropped.
func interviewMessage(template, id string, payload map[string]any) notify.Message {
	profileID, _ := payload["profile_id"].(string)
	return notify.Message{
		ID:        id,
		Template:  notify.OrDefault(template, notify.DefaultTemplateATSInterviewScheduled),
		ProfileID: profileID,
		Variables: withWhatsAppParams(payload),
	}
}

// withWhatsAppParams is payload (an outbox row's, so older rows too) plus
// the WhatsApp template parameters, none empty: Meta rejects an empty one.
// slot_local is the booked time as the seeker reads it ("Mon 15 Dec 2026,
// 10:00 EAT"), in their zone (seeker_timezone) or else their country's.
func withWhatsAppParams(payload map[string]any) map[string]any {
	out := maps.Clone(payload)
	if out == nil {
		out = map[string]any{}
	}
	str := func(key string) string {
		v, _ := payload[key].(string)
		return v
	}
	out[notify.WAKeyJobTitle] = notify.WAText(str("job_title"), notify.WAFallbackJobTitle)
	out[notify.WAKeyEmployerName] = notify.WAText(str("employer_name"), notify.WAFallbackEmployer)
	if start, err := time.Parse(time.RFC3339, str("slot_start")); err == nil {
		out[notify.WAKeySlotLocal] = notify.LocalSlot(start, str("seeker_timezone"), str("country"))
	}
	return out
}

// HeuristicAI produces useful text without an LLM key (still production-usable).
type HeuristicAI struct{}

func (HeuristicAI) ScreenSummary(_ context.Context, job *models.Job, application *models.Application) (string, error) {
	jt, js := "the role", ""
	if job != nil {
		jt = job.Title
		js = job.Description
	}
	sum := "(no candidate summary yet — add notes or import from Stawi talent)"
	if application != nil && application.Summary != "" {
		sum = application.Summary
	}
	return fmt.Sprintf(
		"Screen for %q\n\nCandidate signal:\n%s\n\nSuggested focus:\n"+
			"1. Confirm must-have skills vs JD\n2. Probe recent delivery similar to: %s\n"+
			"3. Logistics (notice period, comp, location)\n4. Decision: advance to interview or reject with reason",
		jt, sum, trimRunes(js, 120),
	), nil
}

func (HeuristicAI) SuggestDurationMin(_ context.Context, job *models.Job) (int, error) {
	if job != nil && strings.Contains(strings.ToLower(job.Title), "design") {
		return 45, nil
	}
	return 30, nil
}

func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// applicantMessage is the "new applicant" message to a post's poster.
func applicantMessage(template, id string, payload map[string]any) notify.Message {
	profileID, _ := payload["profile_id"].(string)
	return notify.Message{
		ID:        id,
		Template:  notify.OrDefault(template, notify.DefaultTemplateATSApplicantNew),
		ProfileID: profileID,
		Variables: payload,
	}
}
