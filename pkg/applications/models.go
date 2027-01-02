package applications

import (
	"encoding/json"
	"time"
)

type ApplicationRecord struct {
	ApplicationID string  `gorm:"primaryKey;type:text"`
	CandidateID   string  `gorm:"type:text;not null;uniqueIndex:applications_candidate_opportunity,priority:1;index:applications_candidate_status_idx,priority:1"`
	OpportunityID string  `gorm:"type:text;not null;uniqueIndex:applications_candidate_opportunity,priority:2"`
	MatchID       string  `gorm:"type:text;not null"`
	Status        string  `gorm:"type:text;not null;index:applications_candidate_status_idx,priority:2"`
	CurrentStage  *string `gorm:"type:text"`
	// SeekerStage is where the seeker says it stands (SeekerStage values);
	// kept apart from Status and CurrentStage, which the platform drives.
	SeekerStage *string `gorm:"type:text"`
	// Channel is how the seeker applied: online, phone or in_person.
	Channel *string `gorm:"type:text"`
	// Source is the Stawi CV tracker source: external or stawi_hire.
	Source string `gorm:"type:text;not null;default:'external'"`
	// SourceRef links a Stawi Hire tracker row to the employer-side
	// applicant record (ATS application id). It is never an employer note.
	SourceRef string `gorm:"type:text;not null;default:''"`
	// Job snapshot for the candidate's own tracker (especially external jobs
	// that are not in the opportunities catalogue).
	JobTitle     string          `gorm:"type:text;not null;default:''"`
	EmployerName string          `gorm:"type:text;not null;default:''"`
	JobURL       string          `gorm:"type:text;not null;default:''"`
	JobSource    string          `gorm:"type:text;not null;default:''"`
	Metadata     json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	// SubmissionConfirmedAt is when the candidate confirmed they submitted
	// an external application; nil means the external link was only opened.
	SubmissionConfirmedAt *time.Time
	SubmittedAt           *time.Time
	LastEmployerEventAt   *time.Time
	LastEventID           *string   `gorm:"type:text"`
	CreatedAt             time.Time `gorm:"not null;default:now();index:applications_candidate_status_idx,priority:3,sort:desc"`
	UpdatedAt             time.Time `gorm:"not null;default:now()"`
}

func (ApplicationRecord) TableName() string { return "applications" }

type NoteRecord struct {
	NoteID        string     `gorm:"primaryKey;type:text"`
	ApplicationID string     `gorm:"type:text;not null;index:application_notes_app_idx,priority:1,where:deleted_at IS NULL"`
	Body          string     `gorm:"type:text;not null"`
	DeletedAt     *time.Time `gorm:"index:application_notes_app_idx,where:deleted_at IS NULL"`
	CreatedAt     time.Time  `gorm:"not null;default:now();index:application_notes_app_idx,priority:2,sort:desc,where:deleted_at IS NULL"`
	UpdatedAt     time.Time  `gorm:"not null;default:now()"`
}

func (NoteRecord) TableName() string { return "application_notes" }

type AttachmentRecord struct {
	AttachmentID  string     `gorm:"primaryKey;type:text"`
	ApplicationID string     `gorm:"type:text;not null;index:application_attachments_app_idx,priority:1,where:deleted_at IS NULL"`
	R2Key         string     `gorm:"type:text;not null"`
	ContentType   string     `gorm:"type:text;not null"`
	Bytes         int64      `gorm:"not null"`
	Filename      *string    `gorm:"type:text"`
	DeletedAt     *time.Time `gorm:"index:application_attachments_app_idx,where:deleted_at IS NULL"`
	CreatedAt     time.Time  `gorm:"not null;default:now();index:application_attachments_app_idx,priority:2,sort:desc,where:deleted_at IS NULL"`
}

func (AttachmentRecord) TableName() string { return "application_attachments" }

type ReminderRecord struct {
	ReminderID    string    `gorm:"primaryKey;type:text"`
	ApplicationID string    `gorm:"type:text;not null;index:application_reminders_app_idx,priority:1,where:deleted_at IS NULL"`
	DueAt         time.Time `gorm:"not null;index:application_reminders_due_idx,where:status = 'pending' AND deleted_at IS NULL;index:application_reminders_app_idx,priority:2,where:deleted_at IS NULL"`
	Status        string    `gorm:"type:text;not null"`
	// Kind is followup or interview; interview reminders are tied to
	// InterviewID and capped at two active reminders per interview.
	Kind           string  `gorm:"type:text;not null;default:'followup'"`
	InterviewID    string  `gorm:"type:text;not null;default:'';index:application_reminders_interview_idx,priority:1,where:deleted_at IS NULL"`
	Note           *string `gorm:"type:text"`
	SnoozedUntil   *time.Time
	LastNotifiedAt *time.Time
	StopReason     string `gorm:"type:text;not null;default:''"`
	OptInSource    string `gorm:"type:text;not null;default:''"`
	CompletedAt    *time.Time
	DeletedAt      *time.Time
	CreatedAt      time.Time `gorm:"not null;default:now()"`
	UpdatedAt      time.Time `gorm:"not null;default:now()"`
}

func (ReminderRecord) TableName() string { return "application_reminders" }

// ReminderSettingsRecord is the candidate's opt-in state for follow-up,
// interview and external-application deadline reminders. All default off; a
// candidate enables them explicitly.
type ReminderSettingsRecord struct {
	CandidateID       string    `gorm:"primaryKey;type:text"`
	FollowupOptIn     bool      `gorm:"not null;default:false"`
	InterviewOptIn    bool      `gorm:"not null;default:false"`
	DeadlineOptIn     bool      `gorm:"not null;default:false"`
	FollowupDelayDays int       `gorm:"not null;default:7"`
	CreatedAt         time.Time `gorm:"not null;default:now()"`
	UpdatedAt         time.Time `gorm:"not null;default:now()"`
}

func (ReminderSettingsRecord) TableName() string { return "candidate_reminder_settings" }

// DraftRecord is a candidate-owned generated draft (follow-up or offer
// reply). Stawi never sends it; the candidate edits and sends it themselves.
type DraftRecord struct {
	DraftID       string          `gorm:"primaryKey;type:text"`
	ApplicationID string          `gorm:"type:text;not null;index:application_drafts_app_idx,priority:1,where:deleted_at IS NULL"`
	Kind          string          `gorm:"type:text;not null;default:'followup'"`
	Subject       string          `gorm:"type:text;not null;default:''"`
	Body          string          `gorm:"type:text;not null;default:''"`
	Facts         json.RawMessage `gorm:"type:jsonb;not null;default:'[]'"`
	Missing       json.RawMessage `gorm:"type:jsonb;not null;default:'[]'"`
	// Provenance is deterministic or llm; Model names the model for an LLM
	// draft (empty for deterministic). The candidate always edits and sends.
	Provenance string    `gorm:"type:text;not null;default:''"`
	Model      string    `gorm:"type:text;not null;default:''"`
	CreatedAt  time.Time `gorm:"not null;default:now();index:application_drafts_app_idx,priority:2,sort:desc,where:deleted_at IS NULL"`
	UpdatedAt  time.Time `gorm:"not null;default:now()"`
	DeletedAt  *time.Time
}

func (DraftRecord) TableName() string { return "application_drafts" }

// InterviewRecord is one candidate-recorded interview (external or a Stawi
// Hire interview the candidate is tracking). Times are stored in UTC and the
// candidate's IANA timezone is kept for display and reminder scheduling.
type InterviewRecord struct {
	InterviewID   string `gorm:"primaryKey;type:text"`
	ApplicationID string `gorm:"type:text;not null;index:application_interviews_app_idx,priority:1,where:deleted_at IS NULL"`
	StageType     string `gorm:"type:text;not null;default:'other'"`
	ScheduledAt   *time.Time
	Timezone      string    `gorm:"type:text;not null;default:''"`
	Location      string    `gorm:"type:text;not null;default:''"`
	MeetingLink   string    `gorm:"type:text;not null;default:''"`
	Notes         string    `gorm:"type:text;not null;default:''"`
	Status        string    `gorm:"type:text;not null;default:'scheduled'"`
	CreatedAt     time.Time `gorm:"not null;default:now();index:application_interviews_app_idx,priority:2,sort:desc,where:deleted_at IS NULL"`
	UpdatedAt     time.Time `gorm:"not null;default:now()"`
	DeletedAt     *time.Time
}

func (InterviewRecord) TableName() string { return "application_interviews" }

// InterviewPrepRecord is one persisted grounded interview brief per
// application/interview. Content is the structured InterviewBrief JSON.
type InterviewPrepRecord struct {
	PrepID        string          `gorm:"primaryKey;type:text"`
	ApplicationID string          `gorm:"type:text;not null;uniqueIndex:uq_interview_preps_app_interview,priority:1"`
	InterviewID   string          `gorm:"type:text;not null;default:'';uniqueIndex:uq_interview_preps_app_interview,priority:2"`
	Content       json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	UserFeedback  string          `gorm:"type:text;not null;default:''"`
	Status        string          `gorm:"type:text;not null;default:'active'"`
	GeneratedAt   time.Time       `gorm:"not null;default:now()"`
	UpdatedAt     time.Time       `gorm:"not null;default:now()"`
}

func (InterviewPrepRecord) TableName() string { return "interview_preps" }

// OfferRecord stores the offer components the candidate records and the
// deterministic negotiation guidance generated only on explicit request once
// the application is in the offer stage.
type OfferRecord struct {
	OfferID             string          `gorm:"primaryKey;type:text"`
	ApplicationID       string          `gorm:"type:text;not null;uniqueIndex:uq_application_offers_app"`
	BaseSalary          string          `gorm:"type:text;not null;default:''"`
	Bonus               string          `gorm:"type:text;not null;default:''"`
	Equity              string          `gorm:"type:text;not null;default:''"`
	Benefits            string          `gorm:"type:text;not null;default:''"`
	Location            string          `gorm:"type:text;not null;default:''"`
	StartDate           string          `gorm:"type:text;not null;default:''"`
	Currency            string          `gorm:"type:text;not null;default:''"`
	Notes               string          `gorm:"type:text;not null;default:''"`
	Guidance            json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	GuidanceGeneratedAt *time.Time
	CreatedAt           time.Time `gorm:"not null;default:now()"`
	UpdatedAt           time.Time `gorm:"not null;default:now()"`
}

func (OfferRecord) TableName() string { return "application_offers" }

type IdempotencyRecord struct {
	CandidateID     string          `gorm:"primaryKey;type:text"`
	Key             string          `gorm:"primaryKey;type:text"`
	RouteGroup      string          `gorm:"primaryKey;type:text"`
	StatusCode      int             `gorm:"not null"`
	ResponseBody    json.RawMessage `gorm:"type:jsonb;not null"`
	ResponseHeaders json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	CreatedAt       time.Time       `gorm:"not null;default:now()"`
	ExpiresAt       time.Time       `gorm:"not null;index"`
}

func (IdempotencyRecord) TableName() string { return "idempotency_keys" }

type EventRecord struct {
	EventID       string          `gorm:"primaryKey;type:text"`
	OccurredAt    time.Time       `gorm:"primaryKey;not null;default:now();index:application_events_app_time_idx,priority:2,sort:desc;index:application_events_candidate_time_idx,priority:2,sort:desc"`
	ApplicationID string          `gorm:"type:text;not null;index:application_events_app_time_idx,priority:1"`
	CandidateID   string          `gorm:"type:text;not null;index:application_events_candidate_time_idx,priority:1"`
	Kind          string          `gorm:"type:text;not null"`
	FromStatus    *string         `gorm:"type:text"`
	ToStatus      *string         `gorm:"type:text"`
	Actor         string          `gorm:"type:text;not null"`
	Data          json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
}

func (EventRecord) TableName() string { return "application_events" }

// ManagedApplicationRecord is the Managed-plan workbench's explicit staff
// actor record for an application recorded on a seeker's behalf. It links
// the staff actor (type and id) and optional idempotency key to the
// candidate's ordinary application row, so the application and its outcomes
// are tracked like any other application. Kept out of candidate-facing
// payloads and exports because ActorID is an internal staff profile id.
type ManagedApplicationRecord struct {
	FulfilmentID   string    `gorm:"primaryKey;type:text"`
	ApplicationID  string    `gorm:"type:text;not null;uniqueIndex:managed_app_records_application_idx"`
	CandidateID    string    `gorm:"type:text;not null;index:managed_app_records_candidate_idx,priority:1"`
	OpportunityID  string    `gorm:"type:text;not null;default:''"`
	IdempotencyKey string    `gorm:"type:text;not null;default:'';uniqueIndex:managed_app_records_candidate_idem_idx,expression:candidate_id\\,idempotency_key,where:idempotency_key <> ''"`
	ActorType      string    `gorm:"type:text;not null;default:'staff'"`
	ActorID        string    `gorm:"type:text;not null"`
	RecordedAt     time.Time `gorm:"not null;default:now();index:managed_app_records_candidate_idx,priority:2,sort:desc"`
	CreatedAt      time.Time `gorm:"not null;default:now()"`
}

func (ManagedApplicationRecord) TableName() string { return "managed_app_records" }

// NotificationOutboxRecord is one durable candidate reminder/closure
// notification waiting for delivery through service-notification. DedupeKey
// makes enqueue idempotent; claim_token/lease_until/attempts make concurrent
// matching replicas claim and retry safely; next_attempt_at backs off failures
// and holds future-due reminders until their due time.
type NotificationOutboxRecord struct {
	ID            string          `gorm:"primaryKey;type:text"`
	CandidateID   string          `gorm:"type:text;not null;index:application_notification_outbox_candidate_idx,priority:1"`
	ApplicationID string          `gorm:"type:text;not null;default:'';index:application_notification_outbox_app_idx,priority:1"`
	ReminderID    string          `gorm:"type:text;not null;default:''"`
	InterviewID   string          `gorm:"type:text;not null;default:''"`
	Kind          string          `gorm:"type:text;not null"`
	DedupeKey     string          `gorm:"type:text;not null;uniqueIndex:application_notification_outbox_dedupe_idx"`
	Payload       json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	Status        string          `gorm:"type:varchar(20);not null;default:'pending';index:application_notification_outbox_due_idx,priority:1"`
	Outcome       string          `gorm:"type:text;not null;default:''"`
	Attempts      int             `gorm:"not null;default:0"`
	ClaimToken    string          `gorm:"type:varchar(40);not null;default:''"`
	LeaseUntil    *time.Time
	NextAttemptAt *time.Time `gorm:"index:application_notification_outbox_due_idx,priority:2"`
	LastError     string     `gorm:"type:text;not null;default:''"`
	CreatedAt     time.Time  `gorm:"not null;default:now()"`
	ModifiedAt    time.Time  `gorm:"not null;default:now()"`
	Version       int        `gorm:"not null;default:0"`
	DeletedAt     *time.Time
}

func (NotificationOutboxRecord) TableName() string {
	return "application_notification_outbox"
}

func Schema() []any {
	return []any{
		&ApplicationRecord{},
		&NoteRecord{},
		&AttachmentRecord{},
		&ReminderRecord{},
		&ReminderSettingsRecord{},
		&DraftRecord{},
		&InterviewRecord{},
		&InterviewPrepRecord{},
		&OfferRecord{},
		&IdempotencyRecord{},
		&EventRecord{},
		&ManagedApplicationRecord{},
		&NotificationOutboxRecord{},
		&OutcomeEventRecord{},
		&OutcomeStateRecord{},
		&OutcomeMilestoneRecord{},
		&OutcomeEvidenceRecord{},
	}
}
