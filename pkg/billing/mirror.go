package billing

import (
	"context"
	"errors"
	"time"
)

// ChangeKind is how a billing subscription change moves the candidate row.
type ChangeKind string

const (
	// ChangePaid: the subscription is paid up to PeriodEnd (activated,
	// billed, or read ACTIVE from billing with a future period end).
	ChangePaid ChangeKind = "paid"
	// ChangePastDue: billing could not collect the renewal; access goes on
	// in the past_due tier until billing settles or cancels it.
	ChangePastDue ChangeKind = "past_due"
	// ChangeCancelled: the subscription will not renew. Access runs to the
	// period end (Ended=false) or is over now (Ended=true).
	ChangeCancelled ChangeKind = "cancelled"
)

// SubscriptionChange is one billing subscription change mirrored onto the
// candidate row.
type SubscriptionChange struct {
	Kind ChangeKind
	// CandidateKey is the candidate's product id or profile id (billing's
	// external_entity_id); empty falls back to SubscriptionID, then ProfileID.
	CandidateKey   string
	ProfileID      string
	SubscriptionID string
	// PlanCode is the seeker plan (starter, managed); empty keeps the row's.
	PlanCode string
	// PeriodEnd is billing's current period end (zero: unknown).
	PeriodEnd         time.Time
	CancelAtPeriodEnd bool
	Ended             bool
	// Receipt, when its Key is set, makes the change at most once: the
	// receipt is inserted in the same transaction and a replay is a no-op.
	Receipt Receipt
}

// Receipt is the idempotency key of one lifecycle effect.
type Receipt struct {
	Key            string
	Event          string
	SubscriptionID string
	InvoiceID      string
	CandidateID    string
}

// ReceiptKey builds the idempotency key of an event on a subscription
// (and invoice, when the event is per invoice).
func ReceiptKey(event, subscriptionID, invoiceID string) string {
	return event + "|" + subscriptionID + "|" + invoiceID
}

// RefundReceiptKey is the receipt a full refund leaves on a subscription:
// once present, no event or sync re-grants that subscription.
func RefundReceiptKey(subscriptionID string) string {
	return ReceiptKey("refund", subscriptionID, "")
}

// ErrCandidateUnknown means no candidate matches a billing subscription
// change; the change is dropped (not retried).
var ErrCandidateUnknown = errors.New("billing: no candidate for subscription")

// BillingSubscriber is a candidate holding a billing subscription.
type BillingSubscriber struct {
	CandidateID           string
	ProfileID             string
	PlanID                string
	BillingSubscriptionID string
}

// RefundOutcome reports what ApplyFullRefund did.
type RefundOutcome struct {
	// Applied is false when the refund was already applied (replay).
	Applied bool
	// EndedAccess is true when the candidate's paid period ended now (the
	// refunded payment is what they currently hold).
	EndedAccess           bool
	CandidateID           string
	BillingSubscriptionID string
}

// SubscriptionMirror persists billing subscription state on candidates.
// *repository.CandidateRepository implements it.
type SubscriptionMirror interface {
	// ApplySubscriptionChange applies ch; applied is false for a receipt
	// replay, a refunded subscription, or a row the change does not touch.
	ApplySubscriptionChange(ctx context.Context, ch SubscriptionChange) (applied bool, err error)
	// ClaimReceipt inserts a receipt on its own; false when it exists.
	ClaimReceipt(ctx context.Context, r Receipt) (bool, error)
	// ReleaseReceipt deletes a claimed receipt whose side effect failed.
	ReleaseReceipt(ctx context.Context, key string) error
	// ListBillingSubscribers returns up to limit candidates with a billing
	// subscription, least recently synced first.
	ListBillingSubscribers(ctx context.Context, limit int) ([]BillingSubscriber, error)
	// TouchBillingSynced records a GetSubscription read of the candidate.
	TouchBillingSynced(ctx context.Context, candidateID string) error
	// ApplyFullRefund ends what the paid checkout promptID bought, once: it
	// claims the checkout's refund marker and changes the candidate in one
	// transaction.
	ApplyFullRefund(ctx context.Context, promptID string) (RefundOutcome, error)
}
