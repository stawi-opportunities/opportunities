// Package emailinsight is Stawi CV's consumer integration with the shared
// Mailbox Service (antinvestor/service-mailbox). It holds only derived
// application email signals and polling cursors — never provider tokens,
// mailbox passwords or full message bodies.
package emailinsight

import (
	"time"
)

const (
	WatchStatusActive       = "active"
	WatchStatusPaused       = "paused"
	WatchStatusDisconnected = "disconnected"

	SignalStatusSuggested  = "suggested"
	SignalStatusConfirmed  = "confirmed"
	SignalStatusCorrected  = "corrected"
	SignalStatusIgnored    = "ignored"
	SignalStatusSuperseded = "superseded"

	ConfirmationCandidate           = "candidate"
	ConfirmationCandidateCorrection = "candidate_correction"
	ConfirmationAuto                = "email_auto"

	KindAcknowledgement = "acknowledgement"
	KindScreening       = "screening"
	KindInfoRequest     = "info_request"
	KindAssessment      = "assessment"
	KindInterviewInvite = "interview_invite"
	KindInterviewChange = "interview_change"
	KindInterviewCancel = "interview_cancel"
	KindOffer           = "offer"
	KindRejection       = "rejection"
	KindRecruiterReply  = "recruiter_reply"
	KindUnrelated       = "unrelated"
)

// MailboxWatch is one candidate mailbox connection Stawi CV polls through the
// Mailbox Service event stream. CandidateID is the platform profile id (JWT
// sub), the same key applications use.
type MailboxWatch struct {
	ID              string     `gorm:"primaryKey;type:text"`
	CandidateID     string     `gorm:"type:text;not null;uniqueIndex:uq_email_mailbox_watches_conn,priority:1"`
	ConnectionID    string     `gorm:"type:text;not null;uniqueIndex:uq_email_mailbox_watches_conn,priority:2"`
	Provider        string     `gorm:"type:text;not null;default:''"`
	Address         string     `gorm:"type:text;not null;default:''"`
	Status          string     `gorm:"type:text;not null;default:'active';index:email_watch_due_idx,priority:1"`
	EventCursor     int64      `gorm:"not null;default:0"`
	NextPollAt      time.Time  `gorm:"not null;default:now();index:email_watch_due_idx,priority:2"`
	LeaseUntil      *time.Time `gorm:"column:lease_until"`
	LastPolledAt    *time.Time
	LastProcessedAt *time.Time
	LastErrorCode   string    `gorm:"type:text;not null;default:''"`
	CreatedAt       time.Time `gorm:"not null;default:now()"`
	UpdatedAt       time.Time `gorm:"not null;default:now()"`
}

func (MailboxWatch) TableName() string { return "email_mailbox_watches" }

// Signal is one application-related email update derived for a candidate.
// It keeps a short excerpt and structured fields for confirmation; the full
// message body remains in the Mailbox Service cache and is never stored here.
type Signal struct {
	ID                 string     `gorm:"primaryKey;type:text"`
	CandidateID        string     `gorm:"type:text;not null;index:email_signal_candidate_idx,priority:1;uniqueIndex:uq_email_signal_message,priority:1"`
	ConnectionID       string     `gorm:"type:text;not null;uniqueIndex:uq_email_signal_message,priority:2"`
	MailboxMessageID   string     `gorm:"type:text;not null;uniqueIndex:uq_email_signal_message,priority:3"`
	ThreadID           string     `gorm:"type:text;not null;default:''"`
	ApplicationID      string     `gorm:"type:text;not null;default:''"`
	OpportunityID      string     `gorm:"type:text;not null;default:''"`
	SignalKind         string     `gorm:"type:text;not null"`
	Confidence         float64    `gorm:"not null;default:0"`
	StageSuggestion    string     `gorm:"type:text;not null;default:''"`
	Employer           string     `gorm:"type:text;not null;default:''"`
	Role               string     `gorm:"type:text;not null;default:''"`
	Deadline           *time.Time `gorm:"column:deadline"`
	EventTime          *time.Time `gorm:"column:event_time"`
	Location           string     `gorm:"type:text;not null;default:''"`
	MeetingLink        string     `gorm:"type:text;not null;default:''"`
	Sender             string     `gorm:"type:text;not null;default:''"`
	SenderDomain       string     `gorm:"type:text;not null;default:''"`
	SenderVerified     bool       `gorm:"not null;default:false"`
	LinkMethod         string     `gorm:"type:text;not null;default:''"`
	LinkConfidence     float64    `gorm:"not null;default:0"`
	LinkEvidenceJSON   string     `gorm:"column:link_evidence;type:jsonb;not null;default:'{}'"`
	Excerpt            string     `gorm:"type:text;not null;default:''"`
	DataJSON           string     `gorm:"type:jsonb;not null;default:'{}'"`
	Status             string     `gorm:"type:text;not null;default:'suggested';index:email_signal_candidate_idx,priority:2"`
	ConfirmationSource string     `gorm:"type:text;not null;default:''"`
	ReceivedAt         time.Time  `gorm:"not null"`
	ConfirmedAt        *time.Time `gorm:"column:confirmed_at"`
	CreatedAt          time.Time  `gorm:"not null;default:now()"`
	UpdatedAt          time.Time  `gorm:"not null;default:now()"`
}

func (Signal) TableName() string { return "email_application_signals" }

// Schema returns the GORM models for matching's setup migration.
func Schema() []any {
	return []any{&MailboxWatch{}, &Signal{}}
}
