package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// ChangeKind is how a billing subscription change moves the candidate row.
type ChangeKind string

const (
	// ChangePaid: the subscription is paid up to PeriodEnd (activated,
	// billed, or read ACTIVE from billing with a future period end).
	ChangePaid ChangeKind = "paid"
	// ChangePastDue: billing could not collect the renewal (past_due, or
	// read SUSPENDED). The row is paused (stored past_due: free tier, plan
	// and billing ids kept) only once both billing's period (PeriodEnd, or
	// the row's when unknown) and the row's own paid period have ended; a
	// past_due while paid time remains changes nothing (the period-end
	// sweep pauses the row when that time runs out).
	ChangePastDue ChangeKind = "past_due"
	// ChangeCancelled: the subscription will not renew. Access runs to the
	// period end (Ended=false) or is over now (Ended=true). A paused row is
	// released at once (see ChangeGone).
	ChangeCancelled ChangeKind = "cancelled"
	// ChangeGone: billing no longer has the subscription (GetSubscription
	// NotFound). A paused row is released: free plan, plan and billing ids
	// cleared, free caps, so the seeker can start a new subscription. An
	// entitled row keeps its paid period (the sweep pauses it at its end,
	// and the next read releases it).
	ChangeGone ChangeKind = "gone"
	// ChangeSuspended: a card dispute (DisputeID) was opened on a payment
	// of the subscription. An entitled row on it is suspended now (free
	// tier; plan, period and billing ids kept). A dispute already closed
	// (its reinstated event arrived first) changes nothing. While any
	// dispute on the subscription is open, no paid change grants access.
	ChangeSuspended ChangeKind = "suspended"
	// ChangeReinstated: the dispute DisputeID was closed in the payer's
	// favour. A suspended row on the subscription is restored when no other
	// dispute on it is open and it was not refunded: paid again while its
	// period runs, else what the period-end sweep would have made it
	// (paused, or cancelled when it was opted out).
	ChangeReinstated ChangeKind = "reinstated"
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
	// PaidInvoiceID, on a paid change whose PeriodEnd billing stated (not
	// estimated), is the invoice whose payment opened that period: its
	// checkout rows record PeriodEnd as the period they paid to
	// (CheckoutRecord.PaidPeriodEnd), which the missed-refund fallback
	// reads.
	PaidInvoiceID string
	// DisputeID is the dispute a suspended / reinstated change is about.
	DisputeID string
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

// ErrDuplicateSubscription means a paid change arrived for a second billing
// subscription while the candidate is entitled on another one (two pending
// checkouts both paid). The row keeps the subscription it holds; the
// mirror flags the duplicate's checkout (activation_outcome
// OutcomeDuplicateSubscription) in the same transaction, and the caller
// cancels the duplicate in billing (CancelDuplicateSubscription) so it
// never renews. Its payment is refunded by support.
var ErrDuplicateSubscription = errors.New("billing: candidate already holds another billing subscription")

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
	EndedAccess bool
	// Deferred is true when ApplyFullRefund recorded the full refund of a
	// billing subscription checkout and left it to the subscription.refunded
	// event, which knows the refunded period.
	Deferred              bool
	CandidateID           string
	BillingSubscriptionID string
}

// SubscriptionRefund is the full refund of one paid invoice of a billing
// subscription (subscription.refunded).
type SubscriptionRefund struct {
	// CandidateKey is billing's external_entity_id (product or profile id).
	CandidateKey   string
	ProfileID      string
	SubscriptionID string
	InvoiceID      string
	// PeriodEnd is the end of the period the refunded invoice paid for
	// (zero: unknown, taken as the current period).
	PeriodEnd      time.Time
	RefundedAmount string
}

// SubscriptionMirror persists billing subscription state on candidates.
// *repository.CandidateRepository implements it.
type SubscriptionMirror interface {
	// ApplySubscriptionChange applies ch; applied is false for a receipt
	// replay, a refunded subscription, or a row the change does not touch.
	// A paid change for a second subscription while the row is entitled on
	// another returns ErrDuplicateSubscription (nothing granted).
	ApplySubscriptionChange(ctx context.Context, ch SubscriptionChange) (applied bool, err error)
	// ClaimReceipt inserts a receipt on its own; false when it exists.
	ClaimReceipt(ctx context.Context, r Receipt) (bool, error)
	// ReleaseReceipt deletes a claimed receipt whose side effect failed.
	ReleaseReceipt(ctx context.Context, key string) error
	// HasReceipt reports whether a receipt with key exists.
	HasReceipt(ctx context.Context, key string) (bool, error)
	// ListBillingSubscribers returns up to limit candidates with a billing
	// subscription that has not ended (entitled or paused, or its period
	// ended less than BillingSyncAfterEnd ago), least recently synced first.
	ListBillingSubscribers(ctx context.Context, limit int) ([]BillingSubscriber, error)
	// TouchBillingSynced records a successful GetSubscription read of the
	// candidate (and clears a recorded NotFound).
	TouchBillingSynced(ctx context.Context, candidateID string) error
	// MarkBillingNotFound records a GetSubscription NotFound for the
	// candidate's subscriptionID (the first one is kept) and the read, and
	// returns since when billing has answered NotFound.
	MarkBillingNotFound(ctx context.Context, candidateID, subscriptionID string) (time.Time, error)
	// ApplyFullRefund ends what the paid pass checkout promptID bought,
	// once: it claims the checkout's refund marker and changes the
	// candidate in one transaction. A billing subscription checkout is only
	// recorded (Deferred) for ApplySubscriptionRefund.
	ApplyFullRefund(ctx context.Context, promptID string) (RefundOutcome, error)
	// ApplySubscriptionRefund ends what one refunded invoice of a billing
	// subscription paid for, once per invoice, the way ApplyFullRefund
	// does (a paid checkout of that invoice is claimed the same way).
	// ErrCandidateUnknown when no candidate holds the subscription.
	ApplySubscriptionRefund(ctx context.Context, rf SubscriptionRefund) (RefundOutcome, error)
}

// BillingSyncAfterEnd is how long after its period ended a candidate's
// billing subscription is still read by the reconciler: long enough for a
// late renewal payment or billing's own cancel to be mirrored, after which
// the subscription is over and no longer polled.
const BillingSyncAfterEnd = 30 * 24 * time.Hour

// BillingNotFoundGrace is how long billing must keep answering NotFound
// for a paused row's subscription before the reconciler releases the row:
// one answer (a misrouted call, a partition mix-up, a restore in
// progress) never ends a plan.
const BillingNotFoundGrace = 24 * time.Hour

// CancelDuplicateSubscription cancels a duplicate billing subscription (see
// ErrDuplicateSubscription) so it never renews, and counts it. A
// FailedPrecondition (no longer active) or NotFound from billing leaves
// nothing to cancel. Other errors are returned for a retry.
func CancelDuplicateSubscription(ctx context.Context, collection CollectionClient, candidateKey, subscriptionID string) error {
	log := util.Log(ctx).WithField("candidate_id", candidateKey).WithField("subscription_id", subscriptionID)
	if collection == nil {
		return fmt.Errorf("%w: cannot cancel duplicate subscription %s", ErrGatewayUnavailable, subscriptionID)
	}
	if _, err := collection.CancelSubscription(ctx, subscriptionID); !CancelDone(err) {
		return fmt.Errorf("billing: cancel duplicate subscription %s: %w", subscriptionID, err)
	}
	telemetry.RecordBillingDuplicateSubscription()
	log.Error("billing: duplicate subscription paid while another is active; cancelled in billing, " +
		"refund it (candidate_checkouts.activation_outcome='duplicate_subscription')")
	return nil
}
