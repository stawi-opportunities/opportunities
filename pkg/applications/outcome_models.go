package applications

import (
	"encoding/json"
	"strings"
	"time"
)

// Outcome is the candidate-visible outcome of an application used by the
// placement metrics pipeline. It matches the unified tracker stages.
type Outcome string

const (
	OutcomeApplied     Outcome = "applied"
	OutcomeInReview    Outcome = "in_review"
	OutcomeInterview   Outcome = "interview"
	OutcomeOffer       Outcome = "offer"
	OutcomeHired       Outcome = "hired"
	OutcomeNotSelected Outcome = "not_selected"
	OutcomeWithdrawn   Outcome = "withdrawn"
	// OutcomeJobClosed records that the linked job closed while the
	// application was active. It is an event, not a candidate outcome: the
	// application's current outcome stays as it was.
	OutcomeJobClosed Outcome = "job_closed"
)

// Valid reports whether o is a stored application outcome.
func (o Outcome) Valid() bool {
	switch o {
	case OutcomeApplied, OutcomeInReview, OutcomeInterview, OutcomeOffer,
		OutcomeHired, OutcomeNotSelected, OutcomeWithdrawn, OutcomeJobClosed:
		return true
	}
	return false
}

// Terminal reports whether o ends the application's lifecycle.
func (o Outcome) Terminal() bool {
	return o == OutcomeHired || o == OutcomeNotSelected || o == OutcomeWithdrawn
}

// OutcomeEventType classifies one row of application_outcome_events.
type OutcomeEventType string

const (
	OutcomeEventApplied      OutcomeEventType = "applied"
	OutcomeEventStageChanged OutcomeEventType = "stage_changed"
	OutcomeEventCorrection   OutcomeEventType = "correction"
	OutcomeEventInterview    OutcomeEventType = "interview_recorded"
	OutcomeEventOffer        OutcomeEventType = "offer_recorded"
	OutcomeEventOutcome      OutcomeEventType = "outcome_recorded"
	OutcomeEventEmployer     OutcomeEventType = "employer_milestone"
	OutcomeEventJobClosed    OutcomeEventType = "job_closed"
)

// OutcomeVerification says how an outcome was established. The five levels
// are the evidence ladder in docs/roadmap/outcome-evidence.md: a seeker's own
// report, a detected or confirmed email signal, an authenticated ATS event, or
// agreement between ATS and email. Proposed confidence defaults live in that
// document and are not live money rules.
type OutcomeVerification string

const (
	// VerificationCandidateReported is the seeker's own report with no
	// supporting ATS or email evidence.
	VerificationCandidateReported OutcomeVerification = "candidate_reported"
	// VerificationEmailDetected is a classified mailbox signal linked to the
	// application that the seeker has not confirmed.
	VerificationEmailDetected OutcomeVerification = "email_detected"
	// VerificationEmailConfirmed is a seeker-confirmed or strongly linked
	// authenticated mailbox signal.
	VerificationEmailConfirmed OutcomeVerification = "email_confirmed"
	// VerificationATSReported is an authenticated Stawi Hire or connected
	// external ATS event.
	VerificationATSReported OutcomeVerification = "ats_reported"
	// VerificationCorroborated is independent ATS and email agreement on the
	// same application and milestone.
	VerificationCorroborated OutcomeVerification = "corroborated"
	// VerificationPlatformConfirmed is the legacy name for an authenticated
	// Stawi Hire employer milestone. Existing records using this value map to
	// VerificationATSReported.
	VerificationPlatformConfirmed = VerificationATSReported
	// LegacyVerificationPlatformConfirmed is the pre-2027 stored value found
	// in existing rows until the backfill migration runs.
	LegacyVerificationPlatformConfirmed OutcomeVerification = "platform_confirmed"
)

// NormalizeOutcomeVerification maps the legacy platform_confirmed value to
// ats_reported and returns the trimmed input otherwise.
func NormalizeOutcomeVerification(v OutcomeVerification) OutcomeVerification {
	s := OutcomeVerification(strings.TrimSpace(string(v)))
	if s == LegacyVerificationPlatformConfirmed {
		return VerificationATSReported
	}
	return s
}

// Valid reports whether v is one of the five evidence levels after legacy
// normalization.
func (v OutcomeVerification) Valid() bool {
	switch NormalizeOutcomeVerification(v) {
	case VerificationCandidateReported, VerificationEmailDetected, VerificationEmailConfirmed,
		VerificationATSReported, VerificationCorroborated:
		return true
	}
	return false
}

// NormalizedATSEvent is the provider-neutral event shape external ATS
// adapters translate into before the matching consumer calls OutcomeStore.
// Provider-specific payloads, signatures and credentials stay in the adapter.
type NormalizedATSEvent struct {
	Provider            string    `json:"provider"`
	ConnectionID        string    `json:"connection_id"`
	ExternalEventID     string    `json:"external_event_id"`
	ExternalCandidateID string    `json:"external_candidate_id"`
	ExternalJobID       string    `json:"external_job_id"`
	ApplicationID       string    `json:"application_id,omitempty"`
	CandidateID         string    `json:"candidate_id,omitempty"`
	Stage               Outcome   `json:"stage"`
	OccurredAt          time.Time `json:"occurred_at"`
	LinkConfidence      float64   `json:"link_confidence"`
}

// OutcomeEventRecord is the append-only, idempotent outcome event ledger.
// DedupeKey is unique across the ledger so retries and replays never insert
// a second metric event.
type OutcomeEventRecord struct {
	EventID         string          `gorm:"primaryKey;type:text"`
	DedupeKey       string          `gorm:"type:text;not null;uniqueIndex:application_outcome_events_dedupe_idx"`
	CandidateID     string          `gorm:"type:text;not null;index:application_outcome_events_candidate_idx,priority:1"`
	ApplicationID   string          `gorm:"type:text;not null;index:application_outcome_events_app_idx,priority:1"`
	EventType       string          `gorm:"type:text;not null"`
	Outcome         string          `gorm:"type:text;not null;default:''"`
	PreviousOutcome string          `gorm:"type:text;not null;default:''"`
	Verification    string          `gorm:"type:text;not null;default:''"`
	Source          string          `gorm:"type:text;not null;default:''"`
	Channel         string          `gorm:"type:text;not null;default:''"`
	JobSource       string          `gorm:"type:text;not null;default:''"`
	Actor           string          `gorm:"type:text;not null;default:''"`
	OccurredAt      time.Time       `gorm:"not null;default:now();index:application_outcome_events_candidate_idx,priority:2,sort:desc"`
	RecordedAt      time.Time       `gorm:"not null;default:now()"`
	Data            json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
}

func (OutcomeEventRecord) TableName() string { return "application_outcome_events" }

// OutcomeStateRecord is the one-row-per-application projection the metrics
// layer aggregates. Every stage correction updates this row in place, so an
// application is counted once by its current outcome and reached milestones
// keep their first timestamps.
type OutcomeStateRecord struct {
	ApplicationID    string     `gorm:"primaryKey;type:text"`
	CandidateID      string     `gorm:"type:text;not null;index:application_outcome_states_candidate_idx"`
	Source           string     `gorm:"type:text;not null;default:''"`
	Channel          string     `gorm:"type:text;not null;default:''"`
	JobSource        string     `gorm:"type:text;not null;default:''"`
	CurrentOutcome   string     `gorm:"type:text;not null;default:''"`
	Verification     string     `gorm:"type:text;not null;default:''"`
	AppliedAt        *time.Time `gorm:"index:application_outcome_states_applied_idx"`
	FirstResponseAt  *time.Time
	FirstInterviewAt *time.Time
	FirstOfferAt     *time.Time
	TerminalOutcome  string `gorm:"type:text;not null;default:''"`
	TerminalAt       *time.Time
	JobClosedAt      *time.Time
	LastEventID      string    `gorm:"type:text;not null;default:''"`
	LastEventAt      time.Time `gorm:"not null;default:now()"`
	CreatedAt        time.Time `gorm:"not null;default:now()"`
	UpdatedAt        time.Time `gorm:"not null;default:now()"`
}

func (OutcomeStateRecord) TableName() string { return "application_outcome_states" }
