package billing

import "time"

type CheckoutRecord struct {
	PromptID       string `gorm:"primaryKey;type:text"`
	CandidateID    string `gorm:"type:text;not null;index:idx_candidate_checkouts_candidate_created,priority:1"`
	PlanID         string `gorm:"type:text;not null"`
	Route          string `gorm:"type:text;not null;default:''"`
	Status         string `gorm:"type:text;not null;default:pending;index:idx_candidate_checkouts_status,priority:1,where:status = 'pending'"`
	SubscriptionID string `gorm:"type:text;not null;default:''"`
	AmountCents    int64  `gorm:"not null;default:0"`
	Currency       string `gorm:"type:text;not null;default:''"`
	// USDCents is the product's price in US cents, and the FX columns the
	// exchange rate AmountCents was worked out at (pkg/fx): units per US
	// dollar in millionths, the daily table it is from and when that was
	// fetched. Empty for a charge in US dollars.
	USDCents     int64      `gorm:"column:usd_cents;not null;default:0"`
	FxRateMicros int64      `gorm:"not null;default:0"`
	FxRateID     string     `gorm:"type:text;not null;default:''"`
	FxRateAt     *time.Time `gorm:"type:timestamptz"`
	Country      string     `gorm:"type:text;not null;default:''"`
	RedirectURL  string     `gorm:"type:text;not null;default:''"`
	Error        string     `gorm:"type:text;not null;default:''"`
	CreatedAt    time.Time  `gorm:"not null;default:now();index:idx_candidate_checkouts_candidate_created,priority:2,sort:desc;index:idx_candidate_checkouts_status,priority:2,where:status = 'pending'"`
	UpdatedAt    time.Time  `gorm:"not null;default:now()"`
	// ActivatedAt marks a paid checkout whose entitlement was granted.
	ActivatedAt *time.Time `gorm:"type:timestamptz;index:idx_candidate_checkouts_paid_unactivated,where:status = 'paid' AND activated_at IS NULL"`
	// ActivationClaimedAt is the lease taken before granting the entitlement,
	// so concurrent webhook / status-poll / reconciler calls cannot both run
	// the side effects (subscription flip, one-time report email).
	ActivationClaimedAt *time.Time `gorm:"type:timestamptz"`
	// ActivationAttempts counts claims; retries stop at MaxActivationAttempts.
	ActivationAttempts int `gorm:"not null;default:0"`
	// NextActivationAt is the backoff gate for the next reconciler retry.
	NextActivationAt *time.Time `gorm:"type:timestamptz"`
	// ActivationError is the last activation failure, for operators.
	ActivationError string `gorm:"type:text;not null;default:''"`
	// PaidAt is when the checkout moved to paid (first time); "newer
	// purchase" decisions compare payment time, not checkout creation.
	PaidAt *time.Time `gorm:"type:timestamptz;index:idx_candidate_checkouts_refund_watch,where:status = 'paid' AND refund_applied_at IS NULL"`
	// ActivationOutcome: applied | superseded (a newer purchase was already
	// active; review for refund) | already_held.
	ActivationOutcome string `gorm:"type:text;not null;default:''"`
	// Kind is "subscription" when the checkout started a service-billing
	// subscription (prompt_id is then billing's checkout session ref), and
	// "invoice" when it pays a billing invoice of a one-time purchase.
	Kind string `gorm:"type:text;not null;default:''"`
	// BillingSubscriptionID / BillingInvoiceID: the billing subscription and
	// signup invoice a subscription checkout pays.
	BillingSubscriptionID string `gorm:"type:text;not null;default:''"`
	BillingInvoiceID      string `gorm:"type:text;not null;default:''"`
	// BillingSessionRef is billing's checkout session of a one-time
	// purchase invoiced in billing (kind "invoice"); prompt_id is then the
	// purchase id, which is the invoice's source_ref.
	BillingSessionRef string `gorm:"type:text;not null;default:'';uniqueIndex:uidx_candidate_checkouts_session_ref,where:billing_session_ref <> ''"`
	// PaidPeriodEnd is the end of the billing period the paid invoice
	// (BillingInvoiceID) opened, set from billing's activated / billed
	// events of that invoice (only moved forward). The missed-refund
	// fallback reads it to end exactly the refunded period.
	PaidPeriodEnd *time.Time `gorm:"type:timestamptz"`
	// RefundState is the checkout refund signal last read for the paid
	// session: '' (none), partial or full; RefundedAmount its amount.
	RefundState    string `gorm:"type:text;not null;default:''"`
	RefundedAmount string `gorm:"type:text;not null;default:''"`
	// RefundCheckedAt rotates the refund watch through paid checkouts.
	RefundCheckedAt *time.Time `gorm:"type:timestamptz"`
	// RefundAppliedAt is the claim that a full refund ended what this
	// payment bought (seeker plans: set once, in the same transaction as
	// the candidate change, so replays never end a later purchase; refunded
	// job posts: set once the withdrawal completed, retried while NULL).
	RefundAppliedAt *time.Time `gorm:"type:timestamptz;index:idx_candidate_checkouts_refund_unapplied,where:status = 'refunded' AND refund_applied_at IS NULL"`
	// RefundCancelledAt is when the refunded subscription's renewal was
	// cancelled in billing; NULL with RefundAppliedAt set means retry.
	RefundCancelledAt *time.Time `gorm:"type:timestamptz"`
	// PartialRefundSeen is the refunded amount of a partial refund already
	// reported to operators ("" when none was): reported again only when
	// the amount changes.
	PartialRefundSeen string `gorm:"type:text;not null;default:''"`
}

func (CheckoutRecord) TableName() string { return "candidate_checkouts" }

func Schema() []any {
	return []any{&CheckoutRecord{}, &PlanBinding{}, &LifecycleReceipt{}}
}

// PlanBinding records which service-billing plan sells a seeker plan: the
// matching setup Job publishes a billing catalog version for the recurring
// plans (SyncCatalog) and writes one row per plan, so checkout finds the
// billing ids by plan code at runtime. Rows of older catalog versions stay
// (Current=false) so lifecycle events of existing subscribers still map
// back to their plan code.
type PlanBinding struct {
	// BillingPlanID is service-billing's plan id.
	BillingPlanID string `gorm:"primaryKey;type:text"`
	// PlanCode is the product plan id (starter, managed).
	PlanCode         string `gorm:"type:text;not null;index:idx_billing_plan_bindings_current_currency,priority:1,where:current"`
	CatalogID        string `gorm:"type:text;not null"`
	CatalogVersionID string `gorm:"type:text;not null"`
	// SpecHash fingerprints the plan as published (code, name, price,
	// currency, interval); a change makes the setup Job publish a new
	// catalog version.
	SpecHash string `gorm:"type:text;not null"`
	// AmountCents / Currency: the monthly price as published (hundredths of
	// the currency unit). Each currency has its own catalog version.
	AmountCents int64     `gorm:"not null"`
	Currency    string    `gorm:"type:text;not null;index:idx_billing_plan_bindings_current_currency,priority:2,where:current"`
	Current     bool      `gorm:"not null;default:false;index:idx_billing_plan_bindings_current_currency,priority:3,where:current"`
	CreatedAt   time.Time `gorm:"not null;default:now()"`
}

func (PlanBinding) TableName() string { return "billing_plan_bindings" }

// LifecycleReceipt is the idempotency claim of one billing lifecycle
// effect (an event per subscription and invoice, or a refund). Inserted in
// the same transaction as the candidate change it guards.
type LifecycleReceipt struct {
	Key            string    `gorm:"primaryKey;type:text"`
	Event          string    `gorm:"type:text;not null"`
	SubscriptionID string    `gorm:"type:text;not null;default:'';index"`
	InvoiceID      string    `gorm:"type:text;not null;default:''"`
	CandidateID    string    `gorm:"type:text;not null;default:''"`
	CreatedAt      time.Time `gorm:"not null;default:now()"`
}

func (LifecycleReceipt) TableName() string { return "billing_lifecycle_receipts" }
