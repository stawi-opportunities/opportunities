// Package scamguarantee implements the scam-job guarantee: when a listing is
// confirmed as a scam, seekers who applied to it through Stawi CV (and hold a
// current paid plan month) are refunded the month's plan payment automatically
// through service-billing's invoice refund contract.
package scamguarantee

import (
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Case statuses. Only Refunded means the refund provider reported success;
// RefundQueued means billing accepted the request but the provider has not
// settled it yet.
const (
	StatusPending        = "pending"
	StatusRefundQueued   = "refund_queued"
	StatusRefunded       = "refunded"
	StatusNoPayment      = "no_payment"
	StatusRevoked        = "revoked"
	StatusManualRequired = "manual_required"
	StatusRefundFailed   = "refund_failed"
	StatusCovered        = "covered"
)

// Case is one scam-job guarantee case for a (listing, seeker, application).
// IdempotencyKey is unique across the table so repeated confirmations, retries
// and concurrent sweeps never create a second case for the same application.
// ClaimToken/LeaseUntil implement lease-based claiming without database locks.
type Case struct {
	domain.BaseModel `gorm:"embedded"`
	IdempotencyKey   string `gorm:"type:text;not null;uniqueIndex:scam_guarantee_cases_idem_idx" json:"idempotency_key"`

	ListingSlug        string `gorm:"type:text;not null;index:scam_guarantee_cases_slug_idx" json:"listing_slug"`
	ListingCanonicalID string `gorm:"type:text;not null;default:'';index:scam_guarantee_cases_listing_idx" json:"listing_canonical_id"`
	ApplicationID      string `gorm:"type:text;not null;default:'';index" json:"application_id"`
	// SeekerID is the application's candidate_id (platform profile id).
	SeekerID string `gorm:"type:text;not null;index:scam_guarantee_cases_seeker_idx" json:"seeker_id"`
	// CandidateProfileID is the product-local candidate_profiles.id when found.
	CandidateProfileID string `gorm:"type:text;not null;default:''" json:"candidate_profile_id,omitempty"`

	// Payment and refund references. PaymentRef is the checkout/payment
	// reference; BillingInvoiceID is the invoice passed to billing.
	PaymentRef       string     `gorm:"type:text;not null;default:''" json:"payment_ref,omitempty"`
	BillingInvoiceID string     `gorm:"type:text;not null;default:'';index" json:"billing_invoice_id,omitempty"`
	RefundReference  string     `gorm:"type:text;not null;default:''" json:"refund_reference,omitempty"`
	RefundID         string     `gorm:"type:text;not null;default:''" json:"refund_id,omitempty"`
	CreditNoteID     string     `gorm:"type:text;not null;default:''" json:"credit_note_id,omitempty"`
	CreditNoteNumber string     `gorm:"type:text;not null;default:''" json:"credit_note_number,omitempty"`
	AmountMinor      int64      `gorm:"not null;default:0" json:"amount_minor,omitempty"`
	Currency         string     `gorm:"type:text;not null;default:''" json:"currency,omitempty"`
	Reason           string     `gorm:"type:text;not null;default:''" json:"reason"`
	Status           string     `gorm:"type:text;not null;default:pending;index;index:scam_guarantee_cases_due_idx,priority:1" json:"status"`
	ConfirmedAt      time.Time  `gorm:"type:timestamptz;not null" json:"confirmed_at"`
	FirstReportedAt  *time.Time `gorm:"type:timestamptz" json:"first_reported_at,omitempty"`
	RequestedAt      *time.Time `gorm:"type:timestamptz" json:"requested_at,omitempty"`
	CompletedAt      *time.Time `gorm:"type:timestamptz" json:"completed_at,omitempty"`
	HandlingSeconds  *int64     `json:"handling_seconds,omitempty"`
	LastError        string     `gorm:"type:text;not null;default:''" json:"last_error,omitempty"`
	Attempts         int        `gorm:"not null;default:0" json:"attempts"`
	ClaimToken       string     `gorm:"type:text;not null;default:''" json:"-"`
	LeaseUntil       *time.Time `gorm:"type:timestamptz" json:"-"`
	NextAttemptAt    *time.Time `gorm:"type:timestamptz;index:scam_guarantee_cases_due_idx,priority:2" json:"next_attempt_at,omitempty"`
}

// TableName is the gorm table name.
func (Case) TableName() string { return "scam_guarantee_cases" }

// Schema is this package's model, AutoMigrated by matching's setup Job with
// the rest of the product schema.
func Schema() []any { return []any{&Case{}} }
