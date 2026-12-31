// Package applyengine is the consent-first, adapter-based foundation for
// preparing and submitting job applications in Stawi CV. Core code resolves a
// target and delegates to registered adapters; it never branches on a
// provider name and never submits without explicit candidate confirmation.
package applyengine

import (
	"context"
	"errors"
	"time"
)

// ConsentVersion is the statement version the candidate consents to when
// opting into assisted/automatic application preparation and submission.
const ConsentVersion = "application_submit_v1"

// Mode is what an adapter can honestly do for a job.
type Mode string

const (
	// ModeAutoSubmit means the server can submit after explicit candidate
	// confirmation and consent (Stawi CV/Stawi Hire jobs through the ATS
	// apply contract). It never means unattended background submission.
	ModeAutoSubmit Mode = "auto_submit"
	// ModeAssistedPrepare prepares the candidate pack and instructions; the
	// candidate finishes on the employer's site.
	ModeAssistedPrepare Mode = "assisted_prepare"
	// ModeExternalDeeplink prepares a pack and an outbound application link
	// without claiming any submission.
	ModeExternalDeeplink Mode = "external_deeplink"
	// ModeUnsupported means the job cannot be applied to through Stawi CV.
	ModeUnsupported Mode = "unsupported"
)

// TargetKind classifies the application destination.
type TargetKind string

const (
	TargetStawiCV     TargetKind = "stawi_cv"
	TargetATS         TargetKind = "ats"
	TargetExternal    TargetKind = "external"
	TargetUnsupported TargetKind = "unsupported"
)

// AttemptStatus is the durable lifecycle state of one submission attempt.
type AttemptStatus string

const (
	StatusPending          AttemptStatus = "pending"
	StatusSubmitted        AttemptStatus = "submitted"
	StatusPrepared         AttemptStatus = "prepared"
	StatusExternalDeeplink AttemptStatus = "external_deeplink"
	StatusAlreadyApplied   AttemptStatus = "already_applied"
	StatusFailed           AttemptStatus = "failed"
	StatusUnsupported      AttemptStatus = "unsupported"
)

var (
	ErrNotOptedIn      = errors.New("applyengine: auto-apply is not enabled")
	ErrConsentRequired = errors.New("applyengine: explicit consent is required")
	ErrConfirmRequired = errors.New("applyengine: explicit confirmation is required")
	ErrIdempotencyKey  = errors.New("applyengine: idempotency key is required")
	ErrJobClosed       = errors.New("applyengine: job is closed")
	ErrUnsupported     = errors.New("applyengine: application target is not supported")
	ErrNotConfigured   = errors.New("applyengine: adapter is not configured")
	ErrNotFound        = errors.New("applyengine: not found")
	ErrInvalidInput    = errors.New("applyengine: invalid input")
)

// Opportunity is the listing/job fields target detection and planning use.
type Opportunity struct {
	ID           string
	Slug         string
	Title        string
	Employer     string
	ApplyURL     string
	HowToApply   string
	Source       string // catalogue source / stawi_hire
	JobSource    string // board/site name when known
	ApplyChannel string // attributes.apply_channel (stawi_hire, stawi_post)
	ATSJobID     string // attributes.ats_job_id
	ATSPlatform  string // attributes.ats_platform / destination method when known
	Status       string
	Hidden       bool
	Closed       bool
	Deadline     *time.Time
	Attributes   map[string]any
}

// JobID is the identifier submitted to the employer/ATS contract.
func (o Opportunity) JobID() string {
	if v := o.ATSJobID; v != "" {
		return v
	}
	return o.ID
}

// CandidateInfo is the subset of grounded candidate profile data a plan may
// preview or include in a pack. No secrets or third-party credentials belong here.
type CandidateInfo struct {
	CandidateID    string
	Name           string
	CurrentTitle   string
	TargetJobTitle string
	Summary        string
	Education      string
	Certifications string
	Skills         []string
	StrongSkills   []string
	Languages      []string
}

// Target is a detected application destination with its resolved adapter.
type Target struct {
	OpportunityID string
	JobID         string
	Title         string
	Employer      string
	Source        string
	ApplyURL      string
	HowToApply    string
	ApplyChannel  string
	AdapterKey    string
	Kind          TargetKind
	Closed        bool
	ClosedReason  string
}

// Capabilities describes what an adapter can do for a job.
type Capabilities struct {
	Key                   string     `json:"key"`
	Kind                  TargetKind `json:"kind"`
	Modes                 []Mode     `json:"modes"`
	SupportsServerSubmit  bool       `json:"supports_server_submit"`
	RequiresConsent       bool       `json:"requires_consent"`
	RequiresConfirmation  bool       `json:"requires_confirmation"`
	ThirdPartyCredentials bool       `json:"third_party_credentials"`
	BrowserAutomation     bool       `json:"browser_automation"`
}

// Preferences is the candidate's durable opt-in/consent state.
type Preferences struct {
	CandidateID    string     `json:"candidate_id,omitempty"`
	Enabled        bool       `json:"enabled"`
	ConsentVersion string     `json:"consent_version,omitempty"`
	ConsentAt      *time.Time `json:"consent_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at,omitempty"`
}

// CandidatePack is the grounded candidate pack prepared for an application.
type CandidatePack struct {
	Name           string   `json:"name,omitempty"`
	Headline       string   `json:"headline,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	Education      string   `json:"education,omitempty"`
	Certifications string   `json:"certifications,omitempty"`
	Languages      []string `json:"languages,omitempty"`
}

// Plan is a preview of what would be submitted and what is missing.
type Plan struct {
	OpportunityID        string         `json:"opportunity_id"`
	JobID                string         `json:"job_id,omitempty"`
	JobTitle             string         `json:"job_title"`
	Employer             string         `json:"employer,omitempty"`
	Source               string         `json:"source,omitempty"`
	TargetKind           TargetKind     `json:"target_kind"`
	AdapterKey           string         `json:"adapter_key"`
	Mode                 Mode           `json:"mode"`
	Eligible             bool           `json:"eligible"`
	BlockedReason        string         `json:"blocked_reason,omitempty"`
	ApplyURL             string         `json:"apply_url,omitempty"`
	Instructions         string         `json:"instructions,omitempty"`
	RequiredInfo         []string       `json:"required_info"`
	RequiredDocuments    []string       `json:"required_documents"`
	Missing              []string       `json:"missing"`
	Warnings             []string       `json:"warnings"`
	ConsentRequired      bool           `json:"consent_required"`
	ConfirmationRequired bool           `json:"confirmation_required"`
	ConsentVersion       string         `json:"consent_version"`
	Capabilities         Capabilities   `json:"capabilities"`
	Pack                 *CandidatePack `json:"pack,omitempty"`
	OptedIn              bool           `json:"opted_in"`
	ConsentRecorded      bool           `json:"consent_recorded"`
}

// PlanRequest is passed to an adapter's Plan.
type PlanRequest struct {
	CandidateID string
	Opportunity Opportunity
	Target      Target
	Candidate   CandidateInfo
	Preferences Preferences
	Now         time.Time
}

// SubmitRequest is passed to an adapter's Submit after the service has
// validated consent, confirmation and the idempotency attempt.
type SubmitRequest struct {
	AttemptID      string
	IdempotencyKey string
	CandidateID    string
	Opportunity    Opportunity
	Target         Target
	Candidate      CandidateInfo
	Preferences    Preferences
	CoverNote      string
	Consent        bool
	Confirmed      bool
	Now            time.Time
}

// AdapterResult is an adapter's honest outcome.
type AdapterResult struct {
	Status        AttemptStatus
	Submitted     bool
	ApplicationID string
	Created       bool
	ApplyURL      string
	Mode          Mode
	Message       string
	Warnings      []string
	Pack          *CandidatePack
	Detail        map[string]any
}

// SubmissionStatus is the status check response from an adapter.
type SubmissionStatus struct {
	Status        AttemptStatus  `json:"status"`
	Message       string         `json:"message,omitempty"`
	ApplicationID string         `json:"application_id,omitempty"`
	Detail        map[string]any `json:"detail,omitempty"`
}

// StatusRequest is passed to Adapter.Status.
type StatusRequest struct {
	CandidateID   string
	AttemptID     string
	ApplicationID string
	Target        Target
}

// Adapter is the extension contract. Each adapter declares its capabilities,
// detects its targets, plans honestly, and submits idempotently only when it
// genuinely can. Adapters that cannot submit server-side must return an
// assisted_prepare or external_deeplink result and never fabricate success.
type Adapter interface {
	Capabilities(Opportunity) Capabilities
	Matches(Opportunity) bool
	Plan(context.Context, PlanRequest) (Plan, error)
	Submit(context.Context, SubmitRequest) (AdapterResult, error)
	Status(context.Context, StatusRequest) (SubmissionStatus, error)
}
