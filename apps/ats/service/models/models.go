// Package models holds ATS persistence models. All embed Frame data.BaseModel
// (tenant_id, partition_id, audit). People are profile_id only — no CRM copy.
package models

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/util"
)

// Job is an employer requisition (ATS source of truth).
type Job struct {
	data.BaseModel `gorm:"embedded"`

	Title       string `gorm:"type:text;not null" json:"title"`
	Description string `gorm:"type:text;not null;default:''" json:"description"`
	Location    string `gorm:"type:text;not null;default:''" json:"location"`
	// EmployerName is the hiring company as shown on the public listing.
	EmployerName  string     `gorm:"type:text;not null;default:''" json:"employer_name"`
	Status        string     `gorm:"type:varchar(20);not null;default:'draft';index" json:"status"`
	Visibility    string     `gorm:"type:varchar(20);not null;default:'private'" json:"visibility"`
	OpportunityID string     `gorm:"type:varchar(50);not null;default:''" json:"opportunity_id"`
	PublishedAt   *time.Time `json:"published_at,omitempty"`
	StageTemplate string     `gorm:"type:text;not null;default:''" json:"stage_template"`
	MetadataJSON  string     `gorm:"type:text;not null;default:'{}'" json:"metadata_json"`
	// ListingRevision counts the job's public-listing changes (publish,
	// unpublish, close, an edit while listed). Each change records an
	// outbox row carrying the revision; the catalog applies a revision only
	// when it is newer than the one it holds, so out-of-order delivery
	// never resurrects an old state.
	ListingRevision int64 `gorm:"not null;default:0" json:"listing_revision"`
	// Origin is who made the job: a Hire workspace (OriginWorkspace) or a
	// free post by a household or small business (OriginPost, with its
	// Post row). Posts take no in-site applications.
	Origin string `gorm:"type:varchar(20);not null;default:'workspace'" json:"origin"`
}

func (Job) TableName() string { return "ats_jobs" }

const (
	JobStatusDraft  = "draft"
	JobStatusOpen   = "open"
	JobStatusClosed = "closed"

	VisibilityPrivate   = "private"
	VisibilityPublished = "published"

	OriginWorkspace = "workspace"
	OriginPost      = "post"
)

// Application is a profile in a job pipeline (employer-side only).
type Application struct {
	data.BaseModel `gorm:"embedded"`

	JobID string `gorm:"type:varchar(50);not null;index" json:"job_id"`
	// ProfileID has at most one active application per job and partition
	// (ats_app_active_unique); rejected, withdrawn and hired ones stay as
	// history, so a profile can re-apply after a rejection.
	ProfileID   string  `gorm:"type:varchar(50);not null;index;uniqueIndex:ats_app_active_unique,expression:tenant_id\\,partition_id\\,job_id\\,profile_id,where:status = 'active' AND deleted_at IS NULL" json:"profile_id"`
	CandidateID string  `gorm:"type:varchar(50);not null;default:''" json:"candidate_id"`
	Stage       string  `gorm:"type:varchar(40);not null;index" json:"stage"`
	Source      string  `gorm:"type:varchar(40);not null;default:'manual'" json:"source"`
	SourceRef   string  `gorm:"type:text;not null;default:''" json:"source_ref"`
	Status      string  `gorm:"type:varchar(20);not null;default:'active';index" json:"status"`
	Summary     string  `gorm:"type:text;not null;default:''" json:"summary"`
	Score       float32 `gorm:"type:real;not null;default:0" json:"score"`
	// ConsentAt is when the candidate agreed to share their profile with
	// this employer (candidate-initiated applications and consented talent).
	ConsentAt *time.Time `json:"consent_at,omitempty"`
	// ConsentText is the exact consent statement the candidate accepted.
	ConsentText string `gorm:"type:text;not null;default:''" json:"consent_text"`
	// CoverNote is the candidate's message to the employer, if any.
	CoverNote string `gorm:"type:text;not null;default:''" json:"cover_note"`
	// ApplicantDeletedAt is when the candidate deleted their account: the
	// row is withdrawn and anonymised (ProfileID is DeletedApplicantPrefix
	// plus the application id; note, consent text, summary and score are
	// cleared).
	ApplicantDeletedAt *time.Time `json:"applicant_deleted_at,omitempty"`
	// StageRevision counts the application's stage transitions. Each
	// Transition records an outbox row carrying the revision for a seeker
	// who applied or consented to discovery; consumers apply a revision only
	// when it is newer than the one they hold, so reordering is harmless.
	StageRevision int64 `gorm:"not null;default:0" json:"stage_revision"`
}

// DeletedApplicantPrefix starts the ProfileID placeholder of an application
// whose candidate deleted their account.
const DeletedApplicantPrefix = "deleted:"

func (Application) TableName() string { return "ats_applications" }

const (
	AppStatusActive    = "active"
	AppStatusRejected  = "rejected"
	AppStatusWithdrawn = "withdrawn"
	AppStatusHired     = "hired"

	SourceManual     = "manual"
	SourceUpload     = "upload"
	SourceStawiMatch = "stawi_match"
	SourceApplyForm  = "apply_form"
	SourceAgent      = "agent"
)

// StageEvent is append-only stage history.
type StageEvent struct {
	data.BaseModel `gorm:"embedded"`

	ApplicationID  string `gorm:"type:varchar(50);not null;index" json:"application_id"`
	FromStage      string `gorm:"type:varchar(40);not null" json:"from_stage"`
	ToStage        string `gorm:"type:varchar(40);not null" json:"to_stage"`
	ActorProfileID string `gorm:"type:varchar(50);not null" json:"actor_profile_id"`
	Note           string `gorm:"type:text;not null;default:''" json:"note"`
}

func (StageEvent) TableName() string { return "ats_stage_events" }

// ApplicationStageChangedV1 is the seeker-visible payload of one ATS stage
// change. It deliberately omits employer notes, internal scores, summaries,
// cover notes and actor ids: those stay in the ATS.
type ApplicationStageChangedV1 struct {
	EventID       string    `json:"event_id"`
	TenantID      string    `json:"tenant_id"`
	PartitionID   string    `json:"partition_id"`
	ApplicationID string    `json:"application_id"`
	ProfileID     string    `json:"profile_id"`
	JobID         string    `json:"job_id"`
	FromStage     string    `json:"from_stage"`
	ToStage       string    `json:"to_stage"`
	Revision      int64     `json:"revision"`
	OccurredAt    time.Time `json:"occurred_at"`
}

// ApplicationStageOutbox is the transactional outbox row for the application
// stage stream. It is written in the same transaction as the application
// update and stage event, only for applications whose candidate applied or
// consented to discovery. Delivery metadata mirrors ats_outbox so the
// publisher/consumer can lease, retry and dead-letter rows.
type ApplicationStageOutbox struct {
	data.BaseModel `gorm:"embedded"`

	ApplicationID  string `gorm:"type:varchar(50);not null;index" json:"application_id"`
	Revision       int64  `gorm:"not null;default:0" json:"revision"`
	PayloadJSON    string `gorm:"type:text;not null" json:"payload_json"`
	Status         string `gorm:"type:varchar(20);not null;default:'pending';index" json:"status"`
	IdempotencyKey string `gorm:"type:varchar(120);not null;uniqueIndex" json:"idempotency_key"`
	Attempts       int    `gorm:"not null;default:0" json:"attempts"`
	// LeaseUntil and ClaimToken are set while one publisher holds the row.
	LeaseUntil    *time.Time `gorm:"index" json:"lease_until,omitempty"`
	ClaimToken    string     `gorm:"type:varchar(40);not null;default:''" json:"-"`
	NextAttemptAt *time.Time `gorm:"index" json:"next_attempt_at,omitempty"`
}

// TableName is the transactional outbox table for stage changes.
func (ApplicationStageOutbox) TableName() string { return "ats_application_stage_outbox" }

// NewApplicationStageOutbox builds a pending outbox row whose payload carries
// only what the seeker may see. a.StageRevision must already be the revision
// of this transition.
func NewApplicationStageOutbox(a *Application, ev *StageEvent, occurredAt time.Time) (*ApplicationStageOutbox, error) {
	if a == nil || ev == nil {
		return nil, fmt.Errorf("ats: stage outbox needs an application and stage event")
	}
	eventID := util.IDString()
	event := ApplicationStageChangedV1{
		EventID:       eventID,
		TenantID:      a.TenantID,
		PartitionID:   a.PartitionID,
		ApplicationID: a.ID,
		ProfileID:     a.ProfileID,
		JobID:         a.JobID,
		FromStage:     ev.FromStage,
		ToStage:       ev.ToStage,
		Revision:      a.StageRevision,
		OccurredAt:    occurredAt.UTC(),
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("ats: encode application stage event: %w", err)
	}
	row := &ApplicationStageOutbox{
		ApplicationID:  a.ID,
		Revision:       a.StageRevision,
		PayloadJSON:    string(raw),
		Status:         OutboxPending,
		IdempotencyKey: "application.stage:" + a.ID + ":" + strconv.FormatInt(a.StageRevision, 10),
	}
	row.ID = eventID
	row.TenantID, row.PartitionID = a.TenantID, a.PartitionID
	return row, nil
}

// Availability is interviewer weekly free windows.
type Availability struct {
	data.BaseModel `gorm:"embedded"`

	// ProfileID has one availability per workspace (ats_avail_tenant_profile):
	// an interviewer can work for several employers.
	ProfileID      string `gorm:"type:varchar(50);not null;uniqueIndex:ats_avail_tenant_profile,expression:tenant_id\\,partition_id\\,profile_id,where:deleted_at IS NULL" json:"profile_id"`
	Timezone       string `gorm:"type:varchar(80);not null;default:'UTC'" json:"timezone"`
	RulesJSON      string `gorm:"type:text;not null;default:'[]'" json:"rules_json"`
	ExceptionsJSON string `gorm:"type:text;not null;default:'[]'" json:"exceptions_json"`
}

func (Availability) TableName() string { return "ats_availability" }

// WeekRule is one recurring weekly window (local to Timezone).
type WeekRule struct {
	Weekday int    `json:"weekday"` // 0=Sunday … 6=Saturday
	Start   string `json:"start"`   // "09:00"
	End     string `json:"end"`
}

// ExceptionDay blocks a calendar date (YYYY-MM-DD).
type ExceptionDay struct {
	Date    string `json:"date"`
	Blocked bool   `json:"blocked"`
}

// Interview is scheduled against an application.
type Interview struct {
	data.BaseModel `gorm:"embedded"`

	ApplicationID string     `gorm:"type:varchar(50);not null;index" json:"application_id"`
	Type          string     `gorm:"type:varchar(40);not null;default:'general'" json:"type"`
	DurationMin   int        `gorm:"not null;default:30" json:"duration_min"`
	PanelJSON     string     `gorm:"type:text;not null;default:'[]'" json:"panel_json"`
	Status        string     `gorm:"type:varchar(20);not null;default:'proposed';index" json:"status"`
	SlotStart     *time.Time `json:"slot_start,omitempty"`
	SlotEnd       *time.Time `json:"slot_end,omitempty"`
	Location      string     `gorm:"type:text;not null;default:''" json:"location"`
	VideoURL      string     `gorm:"type:text;not null;default:''" json:"video_url"`
	ICSUID        string     `gorm:"type:varchar(80);not null;default:''" json:"ics_uid"`
	// CalendarBookingID is the service_calendar booking reserved for this interview.
	CalendarBookingID string `gorm:"type:varchar(50);not null;default:''" json:"calendar_booking_id"`
}

func (Interview) TableName() string { return "ats_interviews" }

const (
	InterviewProposed  = "proposed"
	InterviewScheduled = "scheduled"
	InterviewCompleted = "completed"
	InterviewCanceled  = "canceled"
	InterviewNoShow    = "no_show"
)

// OutboxMessage is a notification intent (email/ICS).
type OutboxMessage struct {
	data.BaseModel `gorm:"embedded"`

	Kind           string `gorm:"type:varchar(40);not null" json:"kind"`
	PayloadJSON    string `gorm:"type:text;not null" json:"payload_json"`
	Status         string `gorm:"type:varchar(20);not null;default:'pending';index" json:"status"`
	IdempotencyKey string `gorm:"type:varchar(120);not null;uniqueIndex" json:"idempotency_key"`
	Attempts       int    `gorm:"not null;default:0" json:"attempts"`
	// LeaseUntil and ClaimToken are set while one sender holds the row
	// (status sending). An expired lease is reclaimed by the next drain.
	LeaseUntil *time.Time `gorm:"index" json:"lease_until,omitempty"`
	ClaimToken string     `gorm:"type:varchar(40);not null;default:''" json:"-"`
	// NextAttemptAt delays the retry of a failed delivery (backoff).
	NextAttemptAt *time.Time `gorm:"index" json:"next_attempt_at,omitempty"`
}

func (OutboxMessage) TableName() string { return "ats_outbox" }

// HireOutcome records results-billing emission (idempotent per application).
type HireOutcome struct {
	data.BaseModel `gorm:"embedded"`

	ApplicationID  string `gorm:"type:varchar(50);not null;uniqueIndex" json:"application_id"`
	JobID          string `gorm:"type:varchar(50);not null;index" json:"job_id"`
	ProfileID      string `gorm:"type:varchar(50);not null" json:"profile_id"`
	BillingRef     string `gorm:"type:varchar(120);not null;default:''" json:"billing_ref"`
	IdempotencyKey string `gorm:"type:varchar(120);not null;uniqueIndex" json:"idempotency_key"`
}

func (HireOutcome) TableName() string { return "ats_hire_outcomes" }

// AiRun audits AI assist calls.
type AiRun struct {
	data.BaseModel `gorm:"embedded"`

	Purpose        string `gorm:"type:varchar(40);not null" json:"purpose"`
	ActorProfileID string `gorm:"type:varchar(50);not null" json:"actor_profile_id"`
	InputHash      string `gorm:"type:varchar(64);not null;default:''" json:"input_hash"`
	OutputJSON     string `gorm:"type:text;not null;default:''" json:"output_json"`
}

func (AiRun) TableName() string { return "ats_ai_runs" }

// IdempotencyRecord stores Connect/API idempotency keys.
type IdempotencyRecord struct {
	data.BaseModel `gorm:"embedded"`

	Key string `gorm:"type:varchar(160);not null" json:"key"`
	// Route is unique with the tenant and key (ats_idem_tenant_key): two
	// tenants may use the same key.
	Route      string `gorm:"type:varchar(120);not null;uniqueIndex:ats_idem_tenant_key,expression:tenant_id\\,key\\,route" json:"route"`
	Response   string `gorm:"type:text;not null;default:''" json:"response"`
	StatusCode int    `gorm:"not null;default:0" json:"status_code"`
	// RequestHash fingerprints the request the key was first used with; a
	// replay with a different request is refused.
	RequestHash string `gorm:"type:varchar(64);not null;default:''" json:"request_hash"`
	// ClaimToken names the one execution that may store the response; a
	// retry that takes the claim over replaces it.
	ClaimToken string `gorm:"type:varchar(50);not null;default:''" json:"claim_token"`
	// ClaimedAt is when ClaimToken was issued.
	ClaimedAt *time.Time `json:"claimed_at"`
}

func (IdempotencyRecord) TableName() string { return "ats_idempotency_keys" }

const (
	OutboxPending                = "pending"
	OutboxSending                = "sending"
	OutboxSent                   = "sent"
	OutboxFailed                 = "failed"
	OutboxKindInterviewScheduled = "interview.scheduled"
	// OutboxKindListing carries a job's public-listing state to the catalog.
	OutboxKindListing = "listing.sync"
	// OutboxKindPostIntakeReply answers a job post sent by WhatsApp or SMS
	// (the confirm link, or how to write the message).
	OutboxKindPostIntakeReply = "post.intake.reply"
	// OutboxKindApplicationUpdated is a candidate's application-status email.
	OutboxKindApplicationUpdated = "application.updated"
	// OutboxKindApplicantNew tells a free post's poster of an application.
	OutboxKindApplicantNew = "applicant.new"
	// OutboxKindPostExpiring tells a poster their post ends soon, with a
	// link to add days.
	OutboxKindPostExpiring = "post.expiring"
	// OutboxKindWorkspaceInvite is a workspace invitation email.
	OutboxKindWorkspaceInvite = "workspace.invite"
	// OutboxKindInterviewProposed asks a candidate to pick an interview time.
	OutboxKindInterviewProposed = "interview.proposed"

	// Why a job left the public board (EmployerListingV1.Reason).
	ListingReasonUnpublished = "unpublished"
	ListingReasonClosed      = "closed"
	// ListingReasonExpired: a post reached its expiry date.
	ListingReasonExpired = "expired"
)

// Schema returns all ATS models for Frame Migrate / AutoMigrate.
func Schema() []any {
	return []any{
		&Job{},
		&Application{},
		&StageEvent{},
		&ApplicationStageOutbox{},
		&Availability{},
		&Interview{},
		&OutboxMessage{},
		&HireOutcome{},
		&AiRun{},
		&IdempotencyRecord{},
		&Workspace{},
		&WorkspaceMember{},
		&WorkspaceInvite{},
		&Post{},
		&PostDraft{},
		&PostCredit{},
		&PostFreeClaim{},
	}
}
