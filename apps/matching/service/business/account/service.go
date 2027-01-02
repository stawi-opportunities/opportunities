// Package account is the seeker's account delete and data export: the
// business rules over everything the seeker owns on the opportunities side.
//
// The sign-in account itself (the platform profile and its contacts) belongs
// to the profile service and is never touched here.
package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
	"github.com/stawi-opportunities/opportunities/pkg/seekerdata"
)

var (
	// ErrPlanRenews refuses a delete while a monthly plan still renews:
	// the seeker cancels it first, so nothing charges them after the
	// account is gone.
	ErrPlanRenews = errors.New("account: a monthly plan still renews")
	// ErrPaymentPending refuses a delete while a payment is still being
	// processed, so a payment never lands on a deleted account.
	ErrPaymentPending = errors.New("account: a payment is still in progress")
)

// pendingPaymentWindow is how long an unpaid checkout counts as in progress;
// older ones were abandoned.
const pendingPaymentWindow = 24 * time.Hour

// Store reads and erases the seeker's rows (seekerdata.Store).
type Store interface {
	Candidates(ctx context.Context, profileID string) ([]domain.CandidateProfile, seekerdata.Keys, error)
	Export(ctx context.Context, keys seekerdata.Keys, lim seekerdata.Limits) (*seekerdata.Data, error)
	Erase(ctx context.Context, keys seekerdata.Keys) (seekerdata.Erased, error)
	AttachmentKeys(ctx context.Context, keys seekerdata.Keys) ([]string, error)
}

// OnSiteApplications are the seeker's applications made on Stawi CV to an
// employer's job, held by the ATS (ATSApplications).
type OnSiteApplications interface {
	// List returns them all (at most maxOnSite), and whether there were more.
	List(ctx context.Context, profileID string) ([]OnSiteApplication, bool, error)
	// Delete withdraws and anonymises them at every employer; returns how
	// many it changed.
	Delete(ctx context.Context, profileID string) (int64, error)
}

// Blobs deletes stored objects by key (the application attachments store).
type Blobs interface {
	Delete(ctx context.Context, key string) error
}

// Payments lists the seeker's checkouts (billing.Store).
type Payments interface {
	ListByCandidate(ctx context.Context, keys []string, limit int) ([]billing.Checkout, error)
}

// Portfolio views and erases the seeker's portfolio (portfolio.Service).
type Portfolio interface {
	View(ctx context.Context, profileID string) (*portfolio.View, error)
	Erase(ctx context.Context, profileID string) (int64, error)
}

// Files deletes a stored file by reference (placement.FilesObjects).
type Files interface {
	DeleteObject(ctx context.Context, ref string) error
}

// MailboxData is Stawi CV's mailbox consumer account contract: export safe
// mailbox connection metadata and erase the profile's mailbox connection data
// in the shared Mailbox Service.
type MailboxData interface {
	ExportForAccount(ctx context.Context, profileID string) (*emailinsight.AccountExport, error)
	DeleteProfileData(ctx context.Context, profileID string) (int64, error)
}

// Service deletes and exports a seeker's data.
type Service struct {
	Store    Store
	Payments Payments // nil: no checkout ledger
	// Portfolio is nil when the portfolio is not wired.
	Portfolio Portfolio
	// CVFiles deletes CVs held in the platform files service; nil when the
	// service is not configured.
	CVFiles Files
	// OnSite is the seeker's applications in the ATS; nil when the ATS is
	// not configured (then a delete is refused: employers would keep them).
	OnSite OnSiteApplications
	// Attachments deletes the files attached to tracked applications; nil
	// when that store is not configured (a delete is then refused while
	// such files exist).
	Attachments Blobs
	// Mailbox erases the seeker's mailbox connection data in the shared
	// Mailbox Service; nil when no connected-email integration is deployed.
	Mailbox MailboxData
	Now     func() time.Time
}

// ErrAttachmentsUnavailable refuses a delete while files attached to tracked
// applications exist and no attachments store is configured to delete
// them, so they are never orphaned.
var ErrAttachmentsUnavailable = errors.New("account: application attachment files cannot be removed right now")

// ErrOnSiteUnavailable refuses a delete while the seeker's applications to
// employers cannot be removed, so they are never left behind.
var ErrOnSiteUnavailable = errors.New("account: applications to employers cannot be removed right now")

// ErrMailboxUnavailable refuses a delete while the seeker's connected mailbox
// data cannot be erased, so no mailbox linkage is orphaned.
var ErrMailboxUnavailable = errors.New("account: connected mailbox data cannot be removed right now")

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Deleted reports what a delete removed and what it kept.
type Deleted struct {
	Deleted bool `json:"deleted"`
	// Removed counts the rows removed per table (and, for the kept payment
	// records, the rows unlinked from the seeker).
	Removed map[string]int64 `json:"removed"`
	// Kept lists, in plain words, what stays.
	Kept []string `json:"kept"`
}

// keptAfterDelete is what a delete leaves, for the response and the UI.
var keptAfterDelete = []string{
	"Your sign-in account (it is shared with other apps and is managed separately).",
	"Applications you made on Stawi CV stay in each employer's hiring list as \"Applicant deleted their account\": withdrawn, with your name, message and CV removed from them.",
	"Payment records the law requires us to keep, with your name removed from them.",
	"Our internal logs of which jobs were shown to you and how applications moved. They cannot be edited and hold an id number, not your name, phone or CV.",
	"Phone numbers and emails read from your CV that were saved in the sign-in contacts service.",
}

// Delete removes everything the seeker owns on the opportunities side. It
// refuses (ErrPlanRenews, ErrPaymentPending) before removing anything when a
// plan still renews or a payment is in progress. Calling it again after it
// succeeded, or after it failed half-way, is safe.
func (s *Service) Delete(ctx context.Context, profileID string) (*Deleted, error) {
	log := util.Log(ctx).WithField("profile_id", profileID)
	rows, keys, err := s.Store.Candidates(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("account delete: %w", err)
	}
	if err := s.checkBilling(ctx, rows, keys); err != nil {
		return nil, err
	}

	removed := map[string]int64{}
	// Everything that can refuse comes first, so a refusal removes nothing.
	if s.OnSite == nil {
		return nil, ErrOnSiteUnavailable
	}
	attachments, err := s.Store.AttachmentKeys(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("account delete: %w", err)
	}
	if len(attachments) > 0 && s.Attachments == nil {
		log.WithField("files", len(attachments)).
			Error("account delete: attachments store not configured (R2_ATTACHMENTS_BUCKET); refusing rather than orphan the files")
		return nil, ErrAttachmentsUnavailable
	}

	// Employers' copies next: a failure here leaves everything in place for
	// a retry, and nothing of the seeker's is left at an employer once the
	// rest is gone.
	n, err := s.OnSite.Delete(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("account delete: applications to employers: %w: %w", ErrOnSiteUnavailable, err)
	}
	removed["employer_applications_anonymised"] = n

	for _, row := range rows {
		ref, ok := filesRef(row.CVStorageURI)
		if !ok {
			continue
		}
		if s.CVFiles == nil {
			log.WithField("media_id", row.CVStorageURI).
				Warn("account delete: files service not configured; CV file left in the files service")
			continue
		}
		if err := s.CVFiles.DeleteObject(ctx, ref); err != nil {
			return nil, fmt.Errorf("account delete: CV file: %w", err)
		}
	}

	for _, key := range attachments {
		if err := s.Attachments.Delete(ctx, key); err != nil {
			return nil, fmt.Errorf("account delete: application attachment file: %w", err)
		}
		removed["application_attachment_files"]++
	}

	if s.Portfolio != nil {
		n, err := s.Portfolio.Erase(ctx, profileID)
		if err != nil {
			return nil, fmt.Errorf("account delete: portfolio: %w", err)
		}
		removed["candidate_portfolio_items"] = n
	}

	if s.Mailbox != nil {
		n, err := s.Mailbox.DeleteProfileData(ctx, profileID)
		if err != nil {
			return nil, fmt.Errorf("account delete: mailbox: %w: %w", ErrMailboxUnavailable, err)
		}
		removed["mailbox_connections"] = n
	}

	erased, err := s.Store.Erase(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("account delete: %w", err)
	}
	for t, n := range erased {
		removed[t] += n
	}
	log.WithField("candidate_rows", len(rows)).Info("account delete: seeker data removed")
	return &Deleted{Deleted: true, Removed: removed, Kept: keptAfterDelete}, nil
}

// filesRef turns a stored CV reference into a files-service object
// reference. Only a files media id qualifies: an archive key (dev fallback)
// is content-addressed and may be shared, so it is left alone.
func filesRef(storageURI string) (string, bool) {
	id := strings.TrimSpace(storageURI)
	if id == "" || strings.ContainsAny(id, "/:") {
		return "", false
	}
	return "files:" + id, true
}

func (s *Service) checkBilling(ctx context.Context, rows []domain.CandidateProfile, keys seekerdata.Keys) error {
	for i := range rows {
		c := &rows[i]
		if c.DeletedAt.Valid {
			continue
		}
		if c.HasBillingSubscription() && billing.HoldsPlan(string(c.Subscription)) && !c.CancelAtPeriodEnd {
			return ErrPlanRenews
		}
	}
	if s.Payments == nil {
		return nil
	}
	checkouts, err := s.Payments.ListByCandidate(ctx, keys.All(), 50)
	if err != nil {
		return fmt.Errorf("account delete: payments: %w", err)
	}
	cutoff := s.now().Add(-pendingPaymentWindow)
	for _, c := range checkouts {
		if c.Status == billing.StatusPending && c.CreatedAt.After(cutoff) {
			return ErrPaymentPending
		}
		if c.Status == billing.StatusPaid && c.ActivatedAt == nil {
			return ErrPaymentPending
		}
	}
	return nil
}

// Bundle is the seeker's data export.
type Bundle struct {
	ExportedAt         time.Time                       `json:"exported_at"`
	About              string                          `json:"about"`
	Profile            *Profile                        `json:"profile"`
	Preferences        *seekerdata.Preferences         `json:"preferences"`
	CV                 *CV                             `json:"cv"`
	SavedJobs          []seekerdata.SavedJob           `json:"saved_jobs"`
	Applications       []seekerdata.Application        `json:"applications"`
	ReminderSettings   *seekerdata.ReminderSettings    `json:"reminder_settings,omitempty"`
	ApplicationDrafts  []seekerdata.Draft              `json:"application_drafts"`
	Interviews         []seekerdata.Interview          `json:"application_interviews"`
	InterviewPreps     []seekerdata.InterviewPrep      `json:"interview_preps"`
	Offers             []seekerdata.Offer              `json:"application_offers"`
	ApplicationEvents  []seekerdata.TimelineEvent      `json:"application_events"`
	OutcomeEvents      []seekerdata.OutcomeEvent       `json:"application_outcome_events"`
	OutcomeStates      []seekerdata.OutcomeState       `json:"application_outcome_states"`
	OutcomeMilestones  []seekerdata.OutcomeMilestone   `json:"application_outcome_milestones"`
	OutcomeEvidence    []seekerdata.OutcomeEvidence    `json:"application_outcome_evidence"`
	SubmitPreferences  *seekerdata.SubmitPreferences   `json:"application_submit_preferences,omitempty"`
	SubmissionAttempts []seekerdata.SubmissionAttempt  `json:"application_submission_attempts"`
	SubmissionEvents   []seekerdata.SubmissionEvent    `json:"application_submission_events"`
	NotificationOutbox []seekerdata.NotificationOutbox `json:"application_notification_outbox"`
	EmailSignals       []emailinsight.Signal           `json:"email_signals"`
	HireStoryConsents  []seekerdata.HireStoryConsent   `json:"hire_story_consents"`
	HireStories        []seekerdata.HireStory          `json:"hire_stories"`
	// Mailbox is the seeker's connected-mailbox metadata (no tokens or bodies).
	Mailbox *emailinsight.AccountExport `json:"mailbox,omitempty"`
	// OnSiteApplications are the applications made on Stawi CV to an
	// employer's job, as the employer received them.
	OnSiteApplications []OnSiteApplication           `json:"onsite_applications"`
	Matches            []seekerdata.Match            `json:"matches"`
	Feedback           []seekerdata.Feedback         `json:"match_feedback"`
	NotificationsSent  []seekerdata.NotificationSent `json:"notifications_sent"`
	Portfolio          *portfolio.View               `json:"portfolio"`
	Notifications      *Notifications                `json:"notifications"`
	Subscription       *Subscription                 `json:"subscription"`
	Truncated          []string                      `json:"truncated,omitempty"`
}

// OnSiteApplication is one application to an employer made on Stawi CV.
type OnSiteApplication struct {
	ID           string     `json:"id"`
	JobID        string     `json:"job_id"`
	JobTitle     string     `json:"job_title,omitempty"`
	Employer     string     `json:"employer,omitempty"`
	Stage        string     `json:"stage"`
	Status       string     `json:"status"`
	CoverNote    string     `json:"cover_note,omitempty"`
	ConsentAt    *time.Time `json:"consent_at,omitempty"`
	AppliedAt    *time.Time `json:"applied_at,omitempty"`
	LastChangeAt *time.Time `json:"last_change_at,omitempty"`
	// StageRevision is the ATS application's monotonic stage transition
	// count. Zero means an older ATS response that did not report it.
	StageRevision int64 `json:"stage_revision,omitempty"`
}

// Profile is the seeker's profile row.
type Profile struct {
	*domain.CandidateProfile
	// MatchAlerts is the setting in effect (domain.MatchAlertsOn), not the
	// stored choice, so it agrees with Notifications.
	MatchAlerts bool `json:"match_alerts"`
	// OnboardingDraft is the unfinished sign-up answers, if any.
	OnboardingDraft json.RawMessage `json:"onboarding_draft,omitempty"`
}

// CV is the seeker's CV as stored and read.
type CV struct {
	FileURL   string          `json:"file_url,omitempty"`
	Score     int             `json:"score,omitempty"`
	ScoredAt  *time.Time      `json:"scored_at,omitempty"`
	Report    json.RawMessage `json:"report,omitempty"`
	Extracted *seekerdata.CV  `json:"extracted,omitempty"`
}

// Notifications are the seeker's message settings.
type Notifications struct {
	EmailDigest     string `json:"email_digest"`
	MatchAlerts     bool   `json:"match_alerts"`
	WeeklySummary   bool   `json:"weekly_summary"`
	MarketingEmails bool   `json:"marketing_emails"`
	Email           bool   `json:"email"`
	WhatsApp        bool   `json:"whatsapp"`
	SMS             bool   `json:"sms"`
	Telegram        bool   `json:"telegram"`
}

// Subscription is the seeker's plan and payments.
type Subscription struct {
	Tier              string     `json:"tier"`
	PlanID            string     `json:"plan_id,omitempty"`
	CurrentPeriodEnd  *time.Time `json:"current_period_end,omitempty"`
	CancelAtPeriodEnd bool       `json:"cancel_at_period_end"`
	Payments          []Payment  `json:"payments"`
}

// Payment is one checkout.
type Payment struct {
	Reference   string     `json:"reference"`
	PlanID      string     `json:"plan_id"`
	Status      string     `json:"status"`
	AmountCents int64      `json:"amount_cents"`
	Currency    string     `json:"currency"`
	CreatedAt   time.Time  `json:"created_at"`
	PaidAt      *time.Time `json:"paid_at,omitempty"`
}

const exportAbout = "Everything Stawi CV holds about you for job matching, as of exported_at, " +
	"and the applications you made on Stawi CV to employers (onsite_applications: what each employer received). " +
	"Your sign-in account (name, phone, email) is kept by the sign-in service and is not in this file. " +
	"Lists longer than 2000 items hold the newest 2000 and are named in truncated. " +
	"Application notes, reminders, queued reminder/closure notification records, generated follow-up/offer drafts, " +
	"interview details, interview prep briefs, offer details, negotiation guidance, the application timeline and " +
	"the outcome metrics ledger/projection, and auto-apply preferences/attempts/status history are included. " +
	"Your hire story consent records and any sealed hire stories published from them are included. " +
	"Connected mailbox metadata (connections and grants) and derived email application signals are included; " +
	"provider tokens, passwords, full email bodies and full mailbox contents are never exported."

// maxPayments bounds the payment history in an export.
const maxPayments = 200

// Export gathers the seeker's data. It changes nothing.
func (s *Service) Export(ctx context.Context, profileID string) (*Bundle, error) {
	rows, keys, err := s.Store.Candidates(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("account export: %w", err)
	}
	data, err := s.Store.Export(ctx, keys, seekerdata.DefaultLimits)
	if err != nil {
		return nil, fmt.Errorf("account export: %w", err)
	}
	b := &Bundle{
		ExportedAt: s.now(), About: exportAbout, Preferences: data.Preferences,
		SavedJobs: data.SavedJobs, Applications: data.Applications, Matches: data.Matches,
		ReminderSettings: data.ReminderSettings, ApplicationDrafts: data.ApplicationDrafts,
		Interviews: data.Interviews, InterviewPreps: data.InterviewPreps, Offers: data.Offers,
		ApplicationEvents:  data.TimelineEvents,
		OutcomeEvents:      data.OutcomeEvents,
		OutcomeStates:      data.OutcomeStates,
		OutcomeMilestones:  data.OutcomeMilestones,
		OutcomeEvidence:    data.OutcomeEvidence,
		SubmitPreferences:  data.SubmitPreferences,
		SubmissionAttempts: data.SubmissionAttempts,
		SubmissionEvents:   data.SubmissionEvents,
		NotificationOutbox: data.NotificationOutbox,
		Feedback:           data.Feedback, NotificationsSent: data.Notifications, EmailSignals: data.EmailSignals,
		HireStoryConsents: data.HireStoryConsents, HireStories: data.HireStories,
		Truncated: data.Truncated,
	}
	if b.EmailSignals == nil {
		b.EmailSignals = []emailinsight.Signal{}
	}
	if b.HireStoryConsents == nil {
		b.HireStoryConsents = []seekerdata.HireStoryConsent{}
	}
	if b.HireStories == nil {
		b.HireStories = []seekerdata.HireStory{}
	}
	if b.NotificationOutbox == nil {
		b.NotificationOutbox = []seekerdata.NotificationOutbox{}
	}
	var live *domain.CandidateProfile
	for i := range rows {
		if !rows[i].DeletedAt.Valid {
			live = &rows[i]
			break
		}
	}
	if live != nil {
		b.Profile = &Profile{CandidateProfile: live, MatchAlerts: live.MatchAlertsOn(), OnboardingDraft: jsonOrNil(live.OnboardingDraft)}
		b.Notifications = &Notifications{
			EmailDigest: live.EmailDigest, MatchAlerts: live.MatchAlertsOn(), WeeklySummary: live.WeeklySummary,
			MarketingEmails: live.MarketingEmails, Email: live.CommEmail, WhatsApp: live.CommWhatsapp,
			SMS: live.CommSMS, Telegram: live.CommTelegram,
		}
		b.Subscription = &Subscription{Tier: string(live.Subscription), PlanID: live.PlanID,
			CurrentPeriodEnd: live.CurrentPeriodEnd, CancelAtPeriodEnd: live.CancelAtPeriodEnd, Payments: []Payment{}}
	}
	if live != nil || data.CV != nil {
		cv := &CV{Extracted: data.CV}
		if live != nil {
			cv.FileURL, cv.Score, cv.ScoredAt, cv.Report = live.CVUrl, live.CVScore, live.CVScoredAt, jsonOrNil(live.CVReportJSON)
		}
		b.CV = cv
	}
	if s.Payments != nil && b.Subscription != nil {
		checkouts, err := s.Payments.ListByCandidate(ctx, keys.All(), maxPayments)
		if err != nil {
			return nil, fmt.Errorf("account export: payments: %w", err)
		}
		for _, c := range checkouts {
			b.Subscription.Payments = append(b.Subscription.Payments, Payment{Reference: c.PromptID, PlanID: c.PlanID,
				Status: string(c.Status), AmountCents: c.AmountCents, Currency: c.Currency, CreatedAt: c.CreatedAt, PaidAt: c.PaidAt})
		}
	}
	b.OnSiteApplications = []OnSiteApplication{}
	if s.OnSite != nil {
		apps, more, err := s.OnSite.List(ctx, profileID)
		if err != nil {
			return nil, fmt.Errorf("account export: applications to employers: %w", err)
		}
		b.OnSiteApplications = apps
		if more {
			b.Truncated = append(b.Truncated, "onsite_applications")
		}
	}
	if s.Portfolio != nil {
		v, err := s.Portfolio.View(ctx, profileID)
		if err != nil {
			return nil, fmt.Errorf("account export: portfolio: %w", err)
		}
		if !v.Empty() {
			b.Portfolio = v
		}
	}
	if s.Mailbox != nil {
		mb, err := s.Mailbox.ExportForAccount(ctx, profileID)
		if err != nil {
			return nil, fmt.Errorf("account export: mailbox: %w", err)
		}
		b.Mailbox = mb
	}
	return b, nil
}

// jsonOrNil returns raw as JSON when it holds a non-empty JSON value.
func jsonOrNil(raw string) json.RawMessage {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" || raw == "[]" || raw == "null" || !json.Valid([]byte(raw)) {
		return nil
	}
	return json.RawMessage(raw)
}
