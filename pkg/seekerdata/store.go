// Package seekerdata reads and erases everything a job seeker owns on the
// opportunities side, for the account export and the account delete.
//
// The seeker's rows are keyed by the platform profile id (the match key, what
// the /me routes write with) or, for a few older tables and the payment
// ledger, by the product candidate id (candidate_profiles.id). Keys holds
// both, and every query matches either.
//
// Nothing here touches the platform profile: the sign-in account belongs to
// the profile service.
package seekerdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
)

// ErasedKey replaces the seeker's id on the records kept after a delete
// (payments and billing receipts): the record stays for the accounts but no
// longer points at a person.
const ErasedKey = "erased"

// feedbackCandidateSetting binds a transaction to one candidate's rows of
// candidate_match_feedback (row-level security, migration
// 20261130_0035_match_feedback_rls.sql).
const feedbackCandidateSetting = "stawi.feedback_candidate"

// Keys are the ids the seeker's rows carry.
type Keys struct {
	// ProfileID is the platform profile id (JWT sub).
	ProfileID string
	// CandidateIDs are the seeker's candidate_profiles ids, soft-deleted
	// rows included.
	CandidateIDs []string
}

// All returns every distinct non-empty key.
func (k Keys) All() []string {
	out := make([]string, 0, len(k.CandidateIDs)+1)
	for _, id := range append([]string{k.ProfileID}, k.CandidateIDs...) {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// Store reads and erases a seeker's rows.
type Store struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewStore builds the store on a Frame pool's DB func.
func NewStore(db func(ctx context.Context, readOnly bool) *gorm.DB) *Store {
	return &Store{db: db}
}

// Candidates returns the seeker's candidate_profiles rows (live first), with
// their keys. A legacy row carries the profile id in id and an empty
// profile_id; it matches too.
func (s *Store) Candidates(ctx context.Context, profileID string) ([]domain.CandidateProfile, Keys, error) {
	keys := Keys{ProfileID: profileID}
	if strings.TrimSpace(profileID) == "" {
		return nil, keys, errors.New("seekerdata: empty profile id")
	}
	var rows []domain.CandidateProfile
	if err := s.db(ctx, false).Unscoped().
		Where("profile_id = ? OR id = ?", profileID, profileID).
		Order("deleted_at DESC NULLS FIRST").Order("created_at").
		Find(&rows).Error; err != nil {
		return nil, keys, fmt.Errorf("seekerdata: load candidate rows: %w", err)
	}
	for _, r := range rows {
		keys.CandidateIDs = append(keys.CandidateIDs, r.ID)
	}
	return rows, keys, nil
}

// asFeedbackCandidate runs fn once per key, each in a short transaction bound
// to that key's feedback rows.
func (s *Store) asFeedbackCandidate(ctx context.Context, readOnly bool, keys []string, fn func(tx *gorm.DB, key string) error) error {
	for _, key := range keys {
		err := s.db(ctx, readOnly).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SELECT set_config('`+feedbackCandidateSetting+`', ?, true)`, key).Error; err != nil {
				return fmt.Errorf("bind feedback candidate: %w", err)
			}
			return fn(tx, key)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Erased counts the rows removed (or, for kept records, unlinked) per table.
type Erased map[string]int64

// Erase hard-deletes every row the seeker owns and unlinks the payment
// records kept for the accounts. Each table is one short statement, children
// before parents and the candidate rows last, so a call that fails half-way
// is finished by calling it again. Portfolio items are erased by the
// portfolio service (row-level security and stored photos).
//
// The append-only ledgers (candidate_match_events, application_events,
// engagement_events, match_run_events) refuse deletes by design and are not
// touched.
func (s *Store) Erase(ctx context.Context, keys Keys) (Erased, error) {
	all := keys.All()
	out := Erased{}
	if len(all) == 0 {
		return out, nil
	}
	db := s.db(ctx, false)
	exec := func(table string, q *gorm.DB) error {
		if q.Error != nil {
			return fmt.Errorf("seekerdata: erase %s: %w", table, q.Error)
		}
		out[table] += q.RowsAffected
		return nil
	}

	apps := db.Model(&applications.ApplicationRecord{}).Select("application_id").Where("candidate_id IN ?", all)
	for _, child := range []struct {
		table string
		model any
	}{
		{"application_notes", &applications.NoteRecord{}},
		{"application_reminders", &applications.ReminderRecord{}},
		{"application_attachments", &applications.AttachmentRecord{}},
		{"application_drafts", &applications.DraftRecord{}},
		{"application_interviews", &applications.InterviewRecord{}},
		{"interview_preps", &applications.InterviewPrepRecord{}},
		{"application_offers", &applications.OfferRecord{}},
	} {
		if err := exec(child.table, db.Where("application_id IN (?)", apps).Delete(child.model)); err != nil {
			return out, err
		}
	}

	byCandidate := []struct {
		table string
		model any
	}{
		{"applications", &applications.ApplicationRecord{}},
		{"managed_app_records", &applications.ManagedApplicationRecord{}},
		{"application_outcome_events", &applications.OutcomeEventRecord{}},
		{"application_outcome_evidence", &applications.OutcomeEvidenceRecord{}},
		{"application_outcome_milestones", &applications.OutcomeMilestoneRecord{}},
		{"application_outcome_states", &applications.OutcomeStateRecord{}},
		{"application_submit_preferences", &applyengine.SubmitPreferenceRecord{}},
		{"application_submission_events", &applyengine.SubmissionEventRecord{}},
		{"application_submission_attempts", &applyengine.SubmissionAttemptRecord{}},
		{"application_notification_outbox", &applications.NotificationOutboxRecord{}},
		{"candidate_reminder_settings", &applications.ReminderSettingsRecord{}},
		{"idempotency_keys", &applications.IdempotencyRecord{}},
		{"candidate_applications", &domain.CandidateApplication{}},
		{"candidate_saved_jobs", &savedjobs.Record{}},
		{"candidate_matches", &matching.CandidateMatchRecord{}},
		{"match_notification_receipts", &matching.MatchNotificationReceiptRecord{}},
		{"match_alert_outbox", &matching.MatchAlertOutboxRecord{}},
		{"candidate_recommendations", &matching.CandidateRecommendationRecord{}},
		{"placement_reembed_outbox", &matching.PlacementReembedOutboxRecord{}},
		{"candidate_match_indexes", &matching.CandidateMatchIndexRecord{}},
		{"candidate_preferences", &matching.CandidatePreferenceRecord{}},
		{"match_rules", &matching.MatchRuleRecord{}},
		{"candidate_placement_profiles", &matching.CandidatePlacementProfileRecord{}},
		{"cv_structure_jobs", &candidatestore.CVStructureJobRecord{}},
		{"cv_upload_attempts", &candidatestore.CVUploadAttemptRecord{}},
		{"candidate_cv_fixes", &candidatestore.CVFixesRecord{}},
		{"email_application_signals", &emailinsight.Signal{}},
		{"email_mailbox_watches", &emailinsight.MailboxWatch{}},
		// Stories first: their consent foreign key is restrictive.
		{"hire_stories", &hirestories.StoryRecord{}},
		{"hire_story_consents", &hirestories.ConsentRecord{}},
	}
	for _, t := range byCandidate {
		if err := exec(t.table, db.Unscoped().Where("candidate_id IN ?", all).Delete(t.model)); err != nil {
			return out, err
		}
	}

	if err := s.asFeedbackCandidate(ctx, false, all, func(tx *gorm.DB, key string) error {
		return exec("candidate_match_feedback",
			tx.Where("candidate_id = ?", key).Delete(&matching.MatchFeedbackRecord{}))
	}); err != nil {
		return out, fmt.Errorf("seekerdata: erase candidate_match_feedback: %w", err)
	}

	// Kept for the accounts and tax, unlinked from the seeker.
	if err := exec("candidate_checkouts", db.Model(&billing.CheckoutRecord{}).
		Where("candidate_id IN ?", all).
		Updates(map[string]any{"candidate_id": ErasedKey, "updated_at": time.Now().UTC()})); err != nil {
		return out, err
	}
	if err := exec("billing_lifecycle_receipts", db.Model(&billing.LifecycleReceipt{}).
		Where("candidate_id IN ?", all).Update("candidate_id", ErasedKey)); err != nil {
		return out, err
	}

	if len(keys.CandidateIDs) > 0 {
		if err := exec("candidate_profiles", db.Unscoped().
			Where("id IN ?", keys.CandidateIDs).Delete(&domain.CandidateProfile{})); err != nil {
			return out, err
		}
	}
	return out, nil
}

// Limits bound each list in an export.
type Limits struct {
	// Rows is the most rows returned per list; the newest are kept.
	Rows int
}

// DefaultLimits keep an export to a few megabytes at most.
var DefaultLimits = Limits{Rows: 2000}

// Data is the seeker's own rows, as exported.
type Data struct {
	Preferences        *Preferences          `json:"preferences"`
	ReminderSettings   *ReminderSettings     `json:"reminder_settings,omitempty"`
	CV                 *CV                   `json:"cv"`
	SavedJobs          []SavedJob            `json:"saved_jobs"`
	Applications       []Application         `json:"applications"`
	ApplicationDrafts  []Draft               `json:"application_drafts"`
	Interviews         []Interview           `json:"application_interviews"`
	InterviewPreps     []InterviewPrep       `json:"interview_preps"`
	Offers             []Offer               `json:"application_offers"`
	TimelineEvents     []TimelineEvent       `json:"application_events"`
	OutcomeEvents      []OutcomeEvent        `json:"application_outcome_events"`
	OutcomeStates      []OutcomeState        `json:"application_outcome_states"`
	OutcomeMilestones  []OutcomeMilestone    `json:"application_outcome_milestones"`
	OutcomeEvidence    []OutcomeEvidence     `json:"application_outcome_evidence"`
	SubmitPreferences  *SubmitPreferences    `json:"application_submit_preferences,omitempty"`
	SubmissionAttempts []SubmissionAttempt   `json:"application_submission_attempts"`
	SubmissionEvents   []SubmissionEvent     `json:"application_submission_events"`
	NotificationOutbox []NotificationOutbox  `json:"application_notification_outbox"`
	Matches            []Match               `json:"matches"`
	Feedback           []Feedback            `json:"match_feedback"`
	Notifications      []NotificationSent    `json:"notifications_sent"`
	EmailSignals       []emailinsight.Signal `json:"email_signals"`
	HireStoryConsents  []HireStoryConsent    `json:"hire_story_consents"`
	HireStories        []HireStory           `json:"hire_stories"`
	// Truncated names the lists cut at Limits.Rows.
	Truncated []string `json:"truncated,omitempty"`
}

// HireStoryConsent is one written consent record for a hire story.
type HireStoryConsent struct {
	ConsentID      string     `json:"consent_id"`
	ApplicationID  string     `json:"application_id"`
	Outcome        string     `json:"outcome"`
	Version        int        `json:"version"`
	ConsentVersion string     `json:"consent_version"`
	ConsentText    string     `json:"consent_text"`
	ConsentAt      time.Time  `json:"consent_at"`
	WithdrawnAt    *time.Time `json:"withdrawn_at,omitempty"`
	DisplayMode    string     `json:"display_mode"`
	AllowedFields  []string   `json:"allowed_fields"`
	Actor          string     `json:"actor"`
}

// HireStory is a sealed public hire story built from a consent record.
type HireStory struct {
	StoryID       string     `json:"story_id"`
	ConsentID     string     `json:"consent_id"`
	ApplicationID string     `json:"application_id"`
	Outcome       string     `json:"outcome"`
	DisplayName   string     `json:"display_name"`
	JobTitle      string     `json:"job_title,omitempty"`
	Employer      string     `json:"employer,omitempty"`
	PublishedAt   time.Time  `json:"published_at"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
}

// Preferences are the matching settings and opt-ins.
type Preferences struct {
	OptIns         json.RawMessage `json:"opt_ins,omitempty"`
	Rules          json.RawMessage `json:"match_rules,omitempty"`
	Kinds          []string        `json:"kinds,omitempty"`
	Countries      []string        `json:"countries,omitempty"`
	SalaryFloorUSD *int            `json:"salary_floor_usd,omitempty"`
	RemoteOnly     bool            `json:"remote_only"`
	DailyCap       int             `json:"daily_cap,omitempty"`
	WeeklyCap      int             `json:"weekly_cap,omitempty"`
	ActiveJobLimit int             `json:"active_job_limit"`
}

// CV is what was read from the seeker's CV and conversations.
type CV struct {
	Summary            string   `json:"summary"`
	Qualifications     string   `json:"qualifications"`
	PreferencesText    string   `json:"preferences"`
	ConversationDigest string   `json:"conversation_digest"`
	Missing            []string `json:"missing,omitempty"`
}

// SavedJob is a saved listing.
type SavedJob struct {
	OpportunityID string    `json:"opportunity_id"`
	Title         string    `json:"title,omitempty"`
	SavedAt       time.Time `json:"saved_at"`
}

// Application is a tracked application with its notes and reminders.
type Application struct {
	ApplicationID string  `json:"application_id"`
	OpportunityID string  `json:"opportunity_id"`
	Status        string  `json:"status"`
	Stage         *string `json:"stage,omitempty"`
	// MyStage and HowApplied are what the seeker recorded themselves.
	MyStage *string `json:"my_stage,omitempty"`
	// Source is external or stawi_hire; SourceRef links Stawi Hire records.
	Source    string `json:"source"`
	SourceRef string `json:"source_ref,omitempty"`
	// JobSnapshot is the candidate-visible job details for the tracker.
	JobTitle              string          `json:"job_title,omitempty"`
	Employer              string          `json:"employer,omitempty"`
	JobURL                string          `json:"job_url,omitempty"`
	JobSource             string          `json:"job_source,omitempty"`
	SubmissionConfirmedAt *time.Time      `json:"submission_confirmed_at,omitempty"`
	HowApplied            *string         `json:"how_applied,omitempty"`
	SubmittedAt           *time.Time      `json:"submitted_at,omitempty"`
	LastEmployerEventAt   *time.Time      `json:"last_employer_event_at,omitempty"`
	CreatedAt             time.Time       `json:"created_at"`
	Metadata              json.RawMessage `json:"metadata,omitempty"`
	Notes                 []string        `json:"notes,omitempty"`
	Reminders             []Reminder      `json:"reminders,omitempty"`
}

// Reminder is an application reminder.
type Reminder struct {
	ReminderID     string     `json:"reminder_id,omitempty"`
	DueAt          time.Time  `json:"due_at"`
	Status         string     `json:"status"`
	Kind           string     `json:"kind,omitempty"`
	InterviewID    string     `json:"interview_id,omitempty"`
	Note           *string    `json:"note,omitempty"`
	SnoozedUntil   *time.Time `json:"snoozed_until,omitempty"`
	LastNotifiedAt *time.Time `json:"last_notified_at,omitempty"`
	StopReason     string     `json:"stop_reason,omitempty"`
	OptInSource    string     `json:"opt_in_source,omitempty"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

// ReminderSettings is the candidate's reminder opt-in state.
type ReminderSettings struct {
	FollowupOptIn     bool      `json:"followup_opt_in"`
	InterviewOptIn    bool      `json:"interview_opt_in"`
	DeadlineOptIn     bool      `json:"deadline_opt_in"`
	FollowupDelayDays int       `json:"followup_delay_days"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// Draft is a persisted generated follow-up or offer reply draft.
type Draft struct {
	DraftID       string    `json:"draft_id"`
	ApplicationID string    `json:"application_id"`
	Kind          string    `json:"kind"`
	Subject       string    `json:"subject"`
	Body          string    `json:"body"`
	Facts         []string  `json:"facts,omitempty"`
	Missing       []string  `json:"missing,omitempty"`
	Provenance    string    `json:"provenance,omitempty"`
	Model         string    `json:"model,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// NotificationOutbox is one candidate reminder/closure notification record
// kept for the seeker's export. Internal lease/claim fields are never exported.
// OutcomeEvent is one entry from the idempotent outcome event ledger.
type OutcomeEvent struct {
	EventID         string          `json:"event_id"`
	ApplicationID   string          `json:"application_id"`
	EventType       string          `json:"event_type"`
	Outcome         string          `json:"outcome"`
	PreviousOutcome string          `json:"previous_outcome,omitempty"`
	Verification    string          `json:"verification,omitempty"`
	Source          string          `json:"source,omitempty"`
	Channel         string          `json:"channel,omitempty"`
	JobSource       string          `json:"job_source,omitempty"`
	Actor           string          `json:"actor,omitempty"`
	OccurredAt      time.Time       `json:"occurred_at"`
	RecordedAt      time.Time       `json:"recorded_at"`
	Data            json.RawMessage `json:"data,omitempty"`
}

// OutcomeState is the candidate's current outcome projection for one application.
type OutcomeState struct {
	ApplicationID    string     `json:"application_id"`
	Source           string     `json:"source,omitempty"`
	Channel          string     `json:"channel,omitempty"`
	JobSource        string     `json:"job_source,omitempty"`
	CurrentOutcome   string     `json:"current_outcome,omitempty"`
	Verification     string     `json:"verification,omitempty"`
	AppliedAt        *time.Time `json:"applied_at,omitempty"`
	FirstResponseAt  *time.Time `json:"first_response_at,omitempty"`
	FirstInterviewAt *time.Time `json:"first_interview_at,omitempty"`
	FirstOfferAt     *time.Time `json:"first_offer_at,omitempty"`
	TerminalOutcome  string     `json:"terminal_outcome,omitempty"`
	TerminalAt       *time.Time `json:"terminal_at,omitempty"`
	JobClosedAt      *time.Time `json:"job_closed_at,omitempty"`
	Disputed         bool       `json:"disputed,omitempty"`
	ConflictReason   string     `json:"conflict_reason,omitempty"`
	Provisional      bool       `json:"provisional,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// OutcomeMilestone is one fused per-application milestone row.
type OutcomeMilestone struct {
	MilestoneID       string     `json:"milestone_id"`
	ApplicationID     string     `json:"application_id"`
	Outcome           string     `json:"outcome"`
	FusedVerification string     `json:"fused_verification,omitempty"`
	Status            string     `json:"status,omitempty"`
	Disputed          bool       `json:"disputed,omitempty"`
	DisputeReason     string     `json:"dispute_reason,omitempty"`
	Counted           bool       `json:"counted"`
	CancelledAt       *time.Time `json:"cancelled_at,omitempty"`
	FirstOccurredAt   time.Time  `json:"first_occurred_at"`
	LatestOccurredAt  time.Time  `json:"latest_occurred_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// OutcomeEvidence is one deduplicated source item behind a milestone. It
// holds only structured source identifiers and levels, never mailbox content
// or sender addresses.
type OutcomeEvidence struct {
	EvidenceID          string    `json:"evidence_id"`
	EvidenceKey         string    `json:"evidence_key"`
	ApplicationID       string    `json:"application_id"`
	Outcome             string    `json:"outcome"`
	Verification        string    `json:"verification,omitempty"`
	SourceKind          string    `json:"source_kind,omitempty"`
	Source              string    `json:"source,omitempty"`
	Provider            string    `json:"provider,omitempty"`
	ConnectionID        string    `json:"connection_id,omitempty"`
	ExternalEventID     string    `json:"external_event_id,omitempty"`
	MailboxConnectionID string    `json:"mailbox_connection_id,omitempty"`
	MailboxMessageID    string    `json:"mailbox_message_id,omitempty"`
	Status              string    `json:"status,omitempty"`
	OccurredAt          time.Time `json:"occurred_at"`
	RecordedAt          time.Time `json:"recorded_at"`
}

// SubmitPreferences is the candidate's auto-apply opt-in/consent state.
type SubmitPreferences struct {
	Enabled        bool       `json:"enabled"`
	ConsentVersion string     `json:"consent_version,omitempty"`
	ConsentAt      *time.Time `json:"consent_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// SubmissionAttempt is one auto-apply submission attempt.
type SubmissionAttempt struct {
	AttemptID      string          `json:"attempt_id"`
	OpportunityID  string          `json:"opportunity_id,omitempty"`
	JobTitle       string          `json:"job_title,omitempty"`
	Employer       string          `json:"employer,omitempty"`
	JobURL         string          `json:"job_url,omitempty"`
	JobSource      string          `json:"job_source,omitempty"`
	AdapterKey     string          `json:"adapter_key,omitempty"`
	Mode           string          `json:"mode,omitempty"`
	Status         string          `json:"status"`
	ApplicationID  string          `json:"application_id,omitempty"`
	Source         string          `json:"source,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	ConsentVersion string          `json:"consent_version,omitempty"`
	ConsentAt      *time.Time      `json:"consent_at,omitempty"`
	Request        json.RawMessage `json:"request,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	Error          string          `json:"error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// SubmissionEvent is one status-history entry for an attempt.
type SubmissionEvent struct {
	EventID   string    `json:"event_id"`
	AttemptID string    `json:"attempt_id"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type NotificationOutbox struct {
	ID            string     `json:"id"`
	ApplicationID string     `json:"application_id"`
	ReminderID    string     `json:"reminder_id,omitempty"`
	InterviewID   string     `json:"interview_id,omitempty"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status"`
	Outcome       string     `json:"outcome,omitempty"`
	Attempts      int        `json:"attempts"`
	LastError     string     `json:"last_error,omitempty"`
	NextAttemptAt *time.Time `json:"next_attempt_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ModifiedAt    time.Time  `json:"modified_at"`
}

// Interview is a candidate-recorded interview.
type Interview struct {
	InterviewID   string     `json:"interview_id"`
	ApplicationID string     `json:"application_id"`
	StageType     string     `json:"stage_type"`
	ScheduledAt   *time.Time `json:"scheduled_at,omitempty"`
	Timezone      string     `json:"timezone,omitempty"`
	Location      string     `json:"location,omitempty"`
	MeetingLink   string     `json:"meeting_link,omitempty"`
	Notes         string     `json:"notes,omitempty"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// InterviewPrep is a persisted grounded interview brief.
type InterviewPrep struct {
	PrepID        string          `json:"prep_id"`
	ApplicationID string          `json:"application_id"`
	InterviewID   string          `json:"interview_id,omitempty"`
	Brief         json.RawMessage `json:"brief"`
	UserFeedback  string          `json:"user_feedback,omitempty"`
	Status        string          `json:"status"`
	GeneratedAt   time.Time       `json:"generated_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// Offer is a candidate-recorded offer and any generated negotiation guidance.
type Offer struct {
	OfferID             string          `json:"offer_id"`
	ApplicationID       string          `json:"application_id"`
	BaseSalary          string          `json:"base_salary,omitempty"`
	Bonus               string          `json:"bonus,omitempty"`
	Equity              string          `json:"equity,omitempty"`
	Benefits            string          `json:"benefits,omitempty"`
	Location            string          `json:"location,omitempty"`
	StartDate           string          `json:"start_date,omitempty"`
	Currency            string          `json:"currency,omitempty"`
	Notes               string          `json:"notes,omitempty"`
	Guidance            json.RawMessage `json:"guidance,omitempty"`
	GuidanceGeneratedAt *time.Time      `json:"guidance_generated_at,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

// TimelineEvent is one row of the append-only application timeline.
type TimelineEvent struct {
	EventID       string          `json:"event_id"`
	OccurredAt    time.Time       `json:"occurred_at"`
	ApplicationID string          `json:"application_id"`
	Kind          string          `json:"kind"`
	Actor         string          `json:"actor"`
	FromStatus    string          `json:"from_status,omitempty"`
	ToStatus      string          `json:"to_status,omitempty"`
	Data          json.RawMessage `json:"data,omitempty"`
}

// Match is one listing matched to the seeker.
type Match struct {
	OpportunityID string     `json:"opportunity_id"`
	Status        string     `json:"status"`
	Score         float64    `json:"score"`
	MatchedAt     time.Time  `json:"matched_at"`
	ViewedAt      *time.Time `json:"viewed_at,omitempty"`
	AppliedAt     *time.Time `json:"applied_at,omitempty"`
	DismissedAt   *time.Time `json:"dismissed_at,omitempty"`
}

// Feedback is the seeker's vote on a match.
type Feedback struct {
	OpportunityID string    `json:"opportunity_id"`
	Vote          string    `json:"vote"`
	Reason        string    `json:"reason,omitempty"`
	ReasonText    string    `json:"reason_text,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// NotificationSent is a match alert sent to the seeker.
type NotificationSent struct {
	OpportunityID string    `json:"opportunity_id"`
	Channel       string    `json:"channel"`
	SentAt        time.Time `json:"sent_at"`
}

// Export reads the seeker's rows. It writes nothing.
func (s *Store) Export(ctx context.Context, keys Keys, lim Limits) (*Data, error) {
	all := keys.All()
	out := &Data{SavedJobs: []SavedJob{}, Applications: []Application{}, ApplicationDrafts: []Draft{},
		Interviews: []Interview{}, InterviewPreps: []InterviewPrep{}, Offers: []Offer{},
		TimelineEvents: []TimelineEvent{}, NotificationOutbox: []NotificationOutbox{}, Matches: []Match{},
		Feedback: []Feedback{}, Notifications: []NotificationSent{}, EmailSignals: []emailinsight.Signal{},
		HireStoryConsents: []HireStoryConsent{}, HireStories: []HireStory{}}
	if len(all) == 0 {
		return out, nil
	}
	if lim.Rows <= 0 {
		lim = DefaultLimits
	}
	db := s.db(ctx, true)
	cut := func(name string, n int) {
		if n > lim.Rows && !slices.Contains(out.Truncated, name) {
			out.Truncated = append(out.Truncated, name)
		}
	}

	if err := s.exportPreferences(db, all, out); err != nil {
		return nil, err
	}

	var placement []matching.CandidatePlacementProfileRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(1).Find(&placement).Error; err != nil {
		return nil, fmt.Errorf("seekerdata: export cv: %w", err)
	}
	if len(placement) == 1 {
		p := placement[0]
		out.CV = &CV{Summary: p.SummaryText, Qualifications: p.QualificationsText,
			PreferencesText: p.PreferencesText, ConversationDigest: p.ConversationDigest, Missing: p.Missing}
	}

	var saved []savedjobs.Record
	if err := db.Where("candidate_id IN ?", all).Order("created_at DESC").Limit(lim.Rows + 1).Find(&saved).Error; err != nil {
		return nil, fmt.Errorf("seekerdata: export saved jobs: %w", err)
	}
	cut("saved_jobs", len(saved))
	titles, err := s.titles(db, saved)
	if err != nil {
		return nil, err
	}
	for _, r := range saved[:min(len(saved), lim.Rows)] {
		out.SavedJobs = append(out.SavedJobs, SavedJob{OpportunityID: r.OpportunityID, Title: titles[r.OpportunityID], SavedAt: r.CreatedAt})
	}

	if err := s.exportApplications(db, all, lim, out, cut); err != nil {
		return nil, err
	}
	if err := s.exportReminderSettings(db, all, out); err != nil {
		return nil, err
	}
	if err := s.exportApplicationExtras(ctx, db, all, lim, out, cut); err != nil {
		return nil, err
	}
	if err := s.exportHireStories(db, all, lim, out, cut); err != nil {
		return nil, err
	}

	var matches []matching.CandidateMatchRecord
	if err := db.Where("candidate_id IN ?", all).Order("created_at DESC").Limit(lim.Rows + 1).Find(&matches).Error; err != nil {
		return nil, fmt.Errorf("seekerdata: export matches: %w", err)
	}
	cut("matches", len(matches))
	for _, m := range matches[:min(len(matches), lim.Rows)] {
		out.Matches = append(out.Matches, Match{OpportunityID: m.OpportunityID, Status: m.Status, Score: m.Score,
			MatchedAt: m.CreatedAt, ViewedAt: m.ViewedAt, AppliedAt: m.AppliedAt, DismissedAt: m.DismissedAt})
	}

	if err := s.asFeedbackCandidate(ctx, true, all, func(tx *gorm.DB, key string) error {
		var rows []matching.MatchFeedbackRecord
		if err := tx.Where("candidate_id = ?", key).Order("updated_at DESC").Limit(lim.Rows + 1).Find(&rows).Error; err != nil {
			return err
		}
		for _, f := range rows {
			if len(out.Feedback) == lim.Rows {
				cut("match_feedback", lim.Rows+1)
				break
			}
			out.Feedback = append(out.Feedback, Feedback{OpportunityID: f.OpportunityID, Vote: f.Vote,
				Reason: f.Reason, ReasonText: f.ReasonText, UpdatedAt: f.UpdatedAt})
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("seekerdata: export feedback: %w", err)
	}

	var sent []matching.MatchNotificationReceiptRecord
	if err := db.Where("candidate_id IN ?", all).Order("sent_at DESC").Limit(lim.Rows + 1).Find(&sent).Error; err != nil {
		return nil, fmt.Errorf("seekerdata: export notifications: %w", err)
	}
	cut("notifications_sent", len(sent))
	for _, n := range sent[:min(len(sent), lim.Rows)] {
		out.Notifications = append(out.Notifications, NotificationSent{OpportunityID: n.OpportunityID, Channel: n.Channel, SentAt: n.SentAt})
	}
	var signals []emailinsight.Signal
	if err := db.Where("candidate_id IN ?", all).Order("received_at DESC, created_at DESC").Limit(lim.Rows + 1).Find(&signals).Error; err != nil {
		return nil, fmt.Errorf("seekerdata: export email signals: %w", err)
	}
	cut("email_signals", len(signals))
	out.EmailSignals = append(out.EmailSignals, signals[:min(len(signals), lim.Rows)]...)
	return out, nil
}

func (s *Store) exportHireStories(db *gorm.DB, all []string, lim Limits, out *Data, cut func(string, int)) error {
	var consents []hirestories.ConsentRecord
	if err := db.Where("profile_id IN ? OR candidate_id IN ?", all, all).
		Order("created_at DESC").Limit(lim.Rows + 1).Find(&consents).Error; err != nil {
		return fmt.Errorf("seekerdata: export hire story consents: %w", err)
	}
	cut("hire_story_consents", len(consents))
	for _, c := range consents[:min(len(consents), lim.Rows)] {
		fields := []string(c.AllowedFields)
		if fields == nil {
			fields = []string{}
		}
		out.HireStoryConsents = append(out.HireStoryConsents, HireStoryConsent{
			ConsentID: c.ID, ApplicationID: c.ApplicationID, Outcome: c.Outcome,
			Version: c.Version, ConsentVersion: c.ConsentVersion, ConsentText: c.ConsentText,
			ConsentAt: c.ConsentAt, WithdrawnAt: c.WithdrawnAt,
			DisplayMode: c.DisplayMode, AllowedFields: fields, Actor: c.Actor,
		})
	}
	var stories []hirestories.StoryRecord
	if err := db.Where("profile_id IN ? OR candidate_id IN ?", all, all).
		Order("published_at DESC").Limit(lim.Rows + 1).Find(&stories).Error; err != nil {
		return fmt.Errorf("seekerdata: export hire stories: %w", err)
	}
	cut("hire_stories", len(stories))
	for _, st := range stories[:min(len(stories), lim.Rows)] {
		out.HireStories = append(out.HireStories, HireStory{
			StoryID: st.ID, ConsentID: st.ConsentID, ApplicationID: st.ApplicationID,
			Outcome: st.Outcome, DisplayName: st.DisplayName, JobTitle: st.JobTitle,
			Employer: st.Employer, PublishedAt: st.PublishedAt, RevokedAt: st.RevokedAt,
		})
	}
	return nil
}

func (s *Store) exportPreferences(db *gorm.DB, all []string, out *Data) error {
	var opt []matching.CandidatePreferenceRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(1).Find(&opt).Error; err != nil {
		return fmt.Errorf("seekerdata: export opt-ins: %w", err)
	}
	var rules []matching.MatchRuleRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(1).Find(&rules).Error; err != nil {
		return fmt.Errorf("seekerdata: export match rules: %w", err)
	}
	// The embedding column is never read (gorm does not map it).
	var idx []matching.CandidateMatchIndexRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(1).Find(&idx).Error; err != nil {
		return fmt.Errorf("seekerdata: export match settings: %w", err)
	}
	var profiles []domain.CandidateProfile
	if err := db.Select("active_job_limit").Where("profile_id IN ? OR id IN ?", all, all).
		Order("updated_at DESC").Limit(1).Find(&profiles).Error; err != nil {
		return fmt.Errorf("seekerdata: export active job limit: %w", err)
	}
	if len(opt) == 0 && len(rules) == 0 && len(idx) == 0 && len(profiles) == 0 {
		return nil
	}
	p := &Preferences{}
	if len(profiles) == 1 {
		p.ActiveJobLimit = matching.NormalizeActiveJobLimit(profiles[0].ActiveJobLimit)
	}
	if len(opt) == 1 {
		p.OptIns = opt[0].OptIns
	}
	if len(rules) == 1 {
		p.Rules = rules[0].Document
	}
	if len(idx) == 1 {
		i := idx[0]
		p.Kinds, p.Countries, p.SalaryFloorUSD, p.RemoteOnly = i.Kinds, i.Countries, i.SalaryFloorUSD, i.RemoteOnly
		p.DailyCap, p.WeeklyCap = i.DailyCap, i.WeeklyCap
	}
	out.Preferences = p
	return nil
}

func (s *Store) exportApplications(db *gorm.DB, all []string, lim Limits, out *Data, cut func(string, int)) error {
	var apps []applications.ApplicationRecord
	if err := db.Where("candidate_id IN ?", all).Order("created_at DESC").Limit(lim.Rows + 1).Find(&apps).Error; err != nil {
		return fmt.Errorf("seekerdata: export applications: %w", err)
	}
	cut("applications", len(apps))
	apps = apps[:min(len(apps), lim.Rows)]
	if len(apps) == 0 {
		return nil
	}
	ids := make([]string, 0, len(apps))
	for _, a := range apps {
		ids = append(ids, a.ApplicationID)
	}
	var notes []applications.NoteRecord
	if err := db.Where("application_id IN ? AND deleted_at IS NULL", ids).Order("created_at").Find(&notes).Error; err != nil {
		return fmt.Errorf("seekerdata: export application notes: %w", err)
	}
	var reminders []applications.ReminderRecord
	if err := db.Where("application_id IN ? AND deleted_at IS NULL", ids).Order("due_at").Find(&reminders).Error; err != nil {
		return fmt.Errorf("seekerdata: export application reminders: %w", err)
	}
	for _, a := range apps {
		ex := Application{ApplicationID: a.ApplicationID, OpportunityID: a.OpportunityID, Status: a.Status,
			Stage: a.CurrentStage, MyStage: a.SeekerStage, HowApplied: a.Channel,
			Source: a.Source, SourceRef: a.SourceRef,
			JobTitle: a.JobTitle, Employer: a.EmployerName, JobURL: a.JobURL, JobSource: a.JobSource,
			SubmissionConfirmedAt: a.SubmissionConfirmedAt, SubmittedAt: a.SubmittedAt,
			LastEmployerEventAt: a.LastEmployerEventAt, CreatedAt: a.CreatedAt, Metadata: a.Metadata}
		for _, n := range notes {
			if n.ApplicationID == a.ApplicationID {
				ex.Notes = append(ex.Notes, n.Body)
			}
		}
		for _, r := range reminders {
			if r.ApplicationID == a.ApplicationID {
				ex.Reminders = append(ex.Reminders, Reminder{
					ReminderID: r.ReminderID, DueAt: r.DueAt, Status: r.Status, Kind: r.Kind,
					InterviewID: r.InterviewID, Note: r.Note, SnoozedUntil: r.SnoozedUntil,
					LastNotifiedAt: r.LastNotifiedAt, StopReason: r.StopReason,
					OptInSource: r.OptInSource, CompletedAt: r.CompletedAt,
				})
			}
		}
		out.Applications = append(out.Applications, ex)
	}
	return nil
}

func (s *Store) exportReminderSettings(db *gorm.DB, all []string, out *Data) error {
	var rows []applications.ReminderSettingsRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(1).Find(&rows).Error; err != nil {
		return fmt.Errorf("seekerdata: export reminder settings: %w", err)
	}
	if len(rows) == 1 {
		r := rows[0]
		out.ReminderSettings = &ReminderSettings{FollowupOptIn: r.FollowupOptIn, InterviewOptIn: r.InterviewOptIn,
			DeadlineOptIn: r.DeadlineOptIn, FollowupDelayDays: r.FollowupDelayDays, UpdatedAt: r.UpdatedAt}
	}
	return nil
}

func (s *Store) exportApplicationExtras(ctx context.Context, db *gorm.DB, all []string, lim Limits, out *Data, cut func(string, int)) error {
	var appIDs []string
	if err := db.Model(&applications.ApplicationRecord{}).Where("candidate_id IN ?", all).
		Order("created_at DESC").Limit(lim.Rows).Pluck("application_id", &appIDs).Error; err != nil {
		return fmt.Errorf("seekerdata: export application ids: %w", err)
	}
	if len(appIDs) > 0 {
		var drafts []applications.DraftRecord
		if err := db.Where("application_id IN ? AND deleted_at IS NULL", appIDs).Order("created_at DESC").Limit(lim.Rows + 1).Find(&drafts).Error; err != nil {
			return fmt.Errorf("seekerdata: export application drafts: %w", err)
		}
		cut("application_drafts", len(drafts))
		for _, d := range drafts[:min(len(drafts), lim.Rows)] {
			var facts, missing []string
			_ = json.Unmarshal(d.Facts, &facts)
			_ = json.Unmarshal(d.Missing, &missing)
			out.ApplicationDrafts = append(out.ApplicationDrafts, Draft{DraftID: d.DraftID,
				ApplicationID: d.ApplicationID, Kind: d.Kind, Subject: d.Subject, Body: d.Body,
				Facts: facts, Missing: missing, Provenance: d.Provenance, Model: d.Model,
				CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt})
		}
		var interviews []applications.InterviewRecord
		if err := db.Where("application_id IN ? AND deleted_at IS NULL", appIDs).Order("created_at DESC").Limit(lim.Rows + 1).Find(&interviews).Error; err != nil {
			return fmt.Errorf("seekerdata: export interviews: %w", err)
		}
		cut("application_interviews", len(interviews))
		for _, iv := range interviews[:min(len(interviews), lim.Rows)] {
			out.Interviews = append(out.Interviews, Interview{InterviewID: iv.InterviewID,
				ApplicationID: iv.ApplicationID, StageType: iv.StageType, ScheduledAt: iv.ScheduledAt,
				Timezone: iv.Timezone, Location: iv.Location, MeetingLink: iv.MeetingLink,
				Notes: iv.Notes, Status: iv.Status, CreatedAt: iv.CreatedAt, UpdatedAt: iv.UpdatedAt})
		}
		var preps []applications.InterviewPrepRecord
		if err := db.Where("application_id IN ?", appIDs).Order("generated_at DESC").Limit(lim.Rows + 1).Find(&preps).Error; err != nil {
			return fmt.Errorf("seekerdata: export interview preps: %w", err)
		}
		cut("interview_preps", len(preps))
		for _, p := range preps[:min(len(preps), lim.Rows)] {
			out.InterviewPreps = append(out.InterviewPreps, InterviewPrep{PrepID: p.PrepID,
				ApplicationID: p.ApplicationID, InterviewID: p.InterviewID, Brief: p.Content,
				UserFeedback: p.UserFeedback, Status: p.Status, GeneratedAt: p.GeneratedAt, UpdatedAt: p.UpdatedAt})
		}
		var offers []applications.OfferRecord
		if err := db.Where("application_id IN ?", appIDs).Order("updated_at DESC").Limit(lim.Rows + 1).Find(&offers).Error; err != nil {
			return fmt.Errorf("seekerdata: export offers: %w", err)
		}
		cut("application_offers", len(offers))
		for _, o := range offers[:min(len(offers), lim.Rows)] {
			out.Offers = append(out.Offers, Offer{OfferID: o.OfferID, ApplicationID: o.ApplicationID,
				BaseSalary: o.BaseSalary, Bonus: o.Bonus, Equity: o.Equity, Benefits: o.Benefits,
				Location: o.Location, StartDate: o.StartDate, Currency: o.Currency, Notes: o.Notes,
				Guidance: o.Guidance, GuidanceGeneratedAt: o.GuidanceGeneratedAt,
				CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt})
		}
	}
	var outbox []applications.NotificationOutboxRecord
	if err := db.Where("candidate_id IN ?", all).Order("created_at DESC").Limit(lim.Rows + 1).Find(&outbox).Error; err != nil {
		return fmt.Errorf("seekerdata: export notification outbox: %w", err)
	}
	cut("application_notification_outbox", len(outbox))
	for _, o := range outbox[:min(len(outbox), lim.Rows)] {
		out.NotificationOutbox = append(out.NotificationOutbox, NotificationOutbox{
			ID: o.ID, ApplicationID: o.ApplicationID, ReminderID: o.ReminderID, InterviewID: o.InterviewID,
			Kind: o.Kind, Status: o.Status, Outcome: o.Outcome, Attempts: o.Attempts,
			LastError: o.LastError, NextAttemptAt: o.NextAttemptAt,
			CreatedAt: o.CreatedAt, ModifiedAt: o.ModifiedAt,
		})
	}
	var events []applications.EventRecord
	if err := db.Where("candidate_id IN ?", all).Order("occurred_at DESC").Limit(lim.Rows + 1).Find(&events).Error; err != nil {
		return fmt.Errorf("seekerdata: export application events: %w", err)
	}
	cut("application_events", len(events))
	for _, e := range events[:min(len(events), lim.Rows)] {
		out.TimelineEvents = append(out.TimelineEvents, TimelineEvent{EventID: e.EventID,
			OccurredAt: e.OccurredAt, ApplicationID: e.ApplicationID, Kind: e.Kind,
			Actor: e.Actor, FromStatus: derefStr(e.FromStatus), ToStatus: derefStr(e.ToStatus), Data: e.Data})
	}
	var outcomeEvents []applications.OutcomeEventRecord
	if err := db.Where("candidate_id IN ?", all).Order("occurred_at DESC").Limit(lim.Rows + 1).Find(&outcomeEvents).Error; err != nil {
		return fmt.Errorf("seekerdata: export outcome events: %w", err)
	}
	cut("application_outcome_events", len(outcomeEvents))
	for _, e := range outcomeEvents[:min(len(outcomeEvents), lim.Rows)] {
		out.OutcomeEvents = append(out.OutcomeEvents, OutcomeEvent{
			EventID: e.EventID, ApplicationID: e.ApplicationID, EventType: e.EventType,
			Outcome: e.Outcome, PreviousOutcome: e.PreviousOutcome, Verification: e.Verification,
			Source: e.Source, Channel: e.Channel, JobSource: e.JobSource, Actor: e.Actor,
			OccurredAt: e.OccurredAt, RecordedAt: e.RecordedAt, Data: e.Data,
		})
	}
	var outcomeStates []applications.OutcomeStateRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(lim.Rows + 1).Find(&outcomeStates).Error; err != nil {
		return fmt.Errorf("seekerdata: export outcome states: %w", err)
	}
	cut("application_outcome_states", len(outcomeStates))
	for _, st := range outcomeStates[:min(len(outcomeStates), lim.Rows)] {
		out.OutcomeStates = append(out.OutcomeStates, OutcomeState{
			ApplicationID: st.ApplicationID, Source: st.Source, Channel: st.Channel,
			JobSource: st.JobSource, CurrentOutcome: st.CurrentOutcome, Verification: st.Verification,
			AppliedAt: st.AppliedAt, FirstResponseAt: st.FirstResponseAt,
			FirstInterviewAt: st.FirstInterviewAt, FirstOfferAt: st.FirstOfferAt,
			TerminalOutcome: st.TerminalOutcome, TerminalAt: st.TerminalAt,
			JobClosedAt: st.JobClosedAt, Disputed: st.Disputed, ConflictReason: st.ConflictReason,
			Provisional: st.Provisional, UpdatedAt: st.UpdatedAt,
		})
	}
	var outcomeMilestones []applications.OutcomeMilestoneRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(lim.Rows + 1).Find(&outcomeMilestones).Error; err != nil {
		return fmt.Errorf("seekerdata: export outcome milestones: %w", err)
	}
	cut("application_outcome_milestones", len(outcomeMilestones))
	for _, m := range outcomeMilestones[:min(len(outcomeMilestones), lim.Rows)] {
		out.OutcomeMilestones = append(out.OutcomeMilestones, OutcomeMilestone{
			MilestoneID: m.MilestoneID, ApplicationID: m.ApplicationID, Outcome: m.Outcome,
			FusedVerification: m.FusedVerification, Status: m.Status, Disputed: m.Disputed,
			DisputeReason: m.DisputeReason, Counted: m.Counted, CancelledAt: m.CancelledAt,
			FirstOccurredAt: m.FirstOccurredAt, LatestOccurredAt: m.LatestOccurredAt,
			UpdatedAt: m.UpdatedAt,
		})
	}
	var outcomeEvidence []applications.OutcomeEvidenceRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(lim.Rows + 1).Find(&outcomeEvidence).Error; err != nil {
		return fmt.Errorf("seekerdata: export outcome evidence: %w", err)
	}
	cut("application_outcome_evidence", len(outcomeEvidence))
	for _, e := range outcomeEvidence[:min(len(outcomeEvidence), lim.Rows)] {
		out.OutcomeEvidence = append(out.OutcomeEvidence, OutcomeEvidence{
			EvidenceID: e.EvidenceID, EvidenceKey: e.EvidenceKey, ApplicationID: e.ApplicationID,
			Outcome: e.Outcome, Verification: e.Verification, SourceKind: e.SourceKind,
			Source: e.Source, Provider: e.Provider, ConnectionID: e.ConnectionID,
			ExternalEventID: e.ExternalEventID, MailboxConnectionID: e.MailboxConnectionID,
			MailboxMessageID: e.MailboxMessageID, Status: e.Status,
			OccurredAt: e.OccurredAt, RecordedAt: e.RecordedAt,
		})
	}
	var pref []applyengine.SubmitPreferenceRecord
	if err := db.Where("candidate_id IN ?", all).Order("updated_at DESC").Limit(1).Find(&pref).Error; err != nil {
		return fmt.Errorf("seekerdata: export submit preferences: %w", err)
	}
	if len(pref) == 1 {
		p := pref[0]
		out.SubmitPreferences = &SubmitPreferences{Enabled: p.Enabled, ConsentVersion: p.ConsentVersion,
			ConsentAt: p.ConsentAt, UpdatedAt: p.UpdatedAt}
	}
	var attempts []applyengine.SubmissionAttemptRecord
	if err := db.Where("candidate_id IN ?", all).Order("created_at DESC").Limit(lim.Rows + 1).Find(&attempts).Error; err != nil {
		return fmt.Errorf("seekerdata: export submission attempts: %w", err)
	}
	cut("application_submission_attempts", len(attempts))
	for _, a := range attempts[:min(len(attempts), lim.Rows)] {
		out.SubmissionAttempts = append(out.SubmissionAttempts, SubmissionAttempt{
			AttemptID: a.AttemptID, OpportunityID: a.OpportunityID, JobTitle: a.JobTitle,
			Employer: a.Employer, JobURL: a.JobURL, JobSource: a.JobSource,
			AdapterKey: a.AdapterKey, Mode: a.Mode, Status: a.Status,
			ApplicationID: a.ApplicationID, Source: a.Source,
			IdempotencyKey: a.IdempotencyKey, ConsentVersion: a.ConsentVersion,
			ConsentAt: a.ConsentAt, Request: a.Request, Result: a.Result,
			Error: a.ErrorText, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
		})
	}
	var submissionEvents []applyengine.SubmissionEventRecord
	if err := db.Where("candidate_id IN ?", all).Order("created_at DESC").Limit(lim.Rows + 1).Find(&submissionEvents).Error; err != nil {
		return fmt.Errorf("seekerdata: export submission events: %w", err)
	}
	cut("application_submission_events", len(submissionEvents))
	for _, e := range submissionEvents[:min(len(submissionEvents), lim.Rows)] {
		out.SubmissionEvents = append(out.SubmissionEvents, SubmissionEvent{
			EventID: e.EventID, AttemptID: e.AttemptID, Status: e.Status,
			Detail: e.Detail, CreatedAt: e.CreatedAt,
		})
	}
	_ = ctx
	return nil
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// AttachmentKeys are the stored object keys of every file the seeker
// attached to an application they track (soft-deleted ones included), so
// the account delete can remove the files before Erase drops the rows.
func (s *Store) AttachmentKeys(ctx context.Context, keys Keys) ([]string, error) {
	all := keys.All()
	if len(all) == 0 {
		return nil, nil
	}
	// The primary: a file attached just before the delete must not be missed
	// (Erase drops the rows on the primary).
	db := s.db(ctx, false)
	var out []string
	apps := db.Model(&applications.ApplicationRecord{}).Select("application_id").Where("candidate_id IN ?", all)
	if err := db.Model(&applications.AttachmentRecord{}).Where("application_id IN (?) AND r2_key <> ''", apps).
		Order("r2_key").Distinct().Pluck("r2_key", &out).Error; err != nil {
		return nil, fmt.Errorf("seekerdata: attachment keys: %w", err)
	}
	return out, nil
}

// titles names the saved listings still in the catalog.
func (s *Store) titles(db *gorm.DB, saved []savedjobs.Record) (map[string]string, error) {
	out := map[string]string{}
	if len(saved) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(saved))
	for _, r := range saved {
		ids = append(ids, r.OpportunityID)
	}
	var rows []struct{ ID, Title string }
	if err := db.Model(&jobqueue.OpportunityRecord{}).Select("canonical_id AS id, title").
		Where("canonical_id IN ?", ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("seekerdata: saved job titles: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = r.Title
	}
	return out, nil
}
