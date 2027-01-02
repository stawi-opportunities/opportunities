package models

import (
	"time"

	"github.com/pitabwire/frame/v3/data"
)

// Employer verification statuses. A verified employer badge is shown only
// while Status is EmployerVerificationVerified; a moderator revocation is
// sticky (re-evaluation never restores the badge on its own).
const (
	EmployerVerificationUnverified = "unverified"
	EmployerVerificationVerified   = "verified"
	EmployerVerificationRevoked    = "revoked"
)

// Verification check codes recorded in EvidenceJSON. They are the documented
// deterministic checks (docs/ops/employer-verification.md); no free text, PII
// or peer internals belong in the evidence.
const (
	VerificationCheckContact         = "verified_contact"
	VerificationCheckCompanyName     = "company_name"
	VerificationCheckCompanyWebsite  = "company_website"
	VerificationCheckPostingHistory  = "posting_history"
	VerificationCheckModerationClear = "moderation_clear"
)

// VerificationCriteriaVersion is the version of the documented checks that
// produced the stored evidence.
const VerificationCriteriaVersion = 1

// VerificationCheck is one deterministic check outcome.
type VerificationCheck struct {
	Code   string `json:"code"`
	Passed bool   `json:"passed"`
}

// VerificationEvidence is the explainable result of an evaluation. It holds
// only check outcomes (booleans and codes), never contact details, listing
// ids or moderator notes.
type VerificationEvidence struct {
	CriteriaVersion int                 `json:"criteria_version"`
	Checks          []VerificationCheck `json:"checks"`
}

// EmployerVerification is the persistent verification state of one company
// workspace: the current status, the evidence of the last evaluation, the
// timestamps, and who revoked it and why. It lives in the workspace registry
// partition with the workspace. No database lock is used; the unique index
// on workspace_id and optimistic version updates keep concurrent writes
// convergent.
type EmployerVerification struct {
	data.BaseModel `gorm:"embedded"`

	WorkspaceID string `gorm:"type:varchar(50);not null;uniqueIndex:ats_employer_verification_workspace" json:"workspace_id"`
	// Status is unverified, verified or revoked.
	Status string `gorm:"type:varchar(20);not null;default:'unverified'" json:"status"`
	// EvidenceJSON is the VerificationEvidence of the last evaluation.
	EvidenceJSON string     `gorm:"type:text;not null;default:'{}'" json:"-"`
	EvaluatedAt  *time.Time `json:"evaluated_at,omitempty"`
	VerifiedAt   *time.Time `json:"verified_at,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	RevokedBy    string     `gorm:"type:varchar(50);not null;default:''" json:"revoked_by,omitempty"`
	// RevocationReason is the moderator's stated reason for a revocation.
	RevocationReason string `gorm:"type:text;not null;default:''" json:"revocation_reason,omitempty"`
}

func (EmployerVerification) TableName() string { return "ats_employer_verifications" }
