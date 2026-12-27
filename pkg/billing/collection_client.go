package billing

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// CollectionClient is the product-facing surface for service-billing
// CollectionService (StartSubscription / ConfirmPayment / CancelSubscription).
// Recurring rebills are owned by billing's RenewalSweeper — products only
// start, confirm, cancel, and mirror lifecycle events into entitlement cache.
type CollectionClient interface {
	StartSubscription(ctx context.Context, in StartSubscriptionRequest) (StartSubscriptionResult, error)
	ConfirmPayment(ctx context.Context, sessionRef string) (ConfirmPaymentResult, error)
	CancelSubscription(ctx context.Context, subscriptionID string) (CancelSubscriptionResult, error)
	// CollectPayment opens the hosted checkout page for an issued invoice
	// (a renewal billing could not charge on its own).
	CollectPayment(ctx context.Context, in CollectPaymentRequest) (StartSubscriptionResult, error)
}

// CollectPaymentRequest mirrors CollectionService.CollectPayment.
type CollectPaymentRequest struct {
	InvoiceID     string
	ReturnURL     string
	Methods       []string
	PublicBaseURL string
	// Alternatives are other ways the product takes this payment, linked
	// from billing's checkout page when its own methods cannot (card in
	// USD for a KES invoice).
	Alternatives []HostedAlternative
}

// StartSubscriptionRequest mirrors CollectionService.StartSubscription.
type StartSubscriptionRequest struct {
	ProfileID          string
	PlanID             string
	CatalogVersionID   string
	Currency           string
	ReturnURL          string
	PayerDisplayName   string
	Methods            []string
	PublicBaseURL      string
	ExternalEntityID   string
	ExternalEntityType string
	IntegrationRouteID string
	Metadata           map[string]string
	// Alternatives are other ways the product takes the first payment,
	// linked from the hosted page (card in USD for a KES subscription).
	Alternatives []HostedAlternative
}

// StartSubscriptionResult is the redirect / already-complete outcome.
type StartSubscriptionResult struct {
	PageURL         string
	SessionRef      string
	InvoiceID       string
	SubscriptionID  string
	AlreadyComplete bool
}

// ConfirmPaymentResult settles a hosted session.
type ConfirmPaymentResult struct {
	InvoiceID         string
	InvoiceState      string
	SubscriptionID    string
	SubscriptionState string
	Paid              bool
}

// InvoiceVoided reports that the confirmed session's invoice is voided.
// Billing answers so only for a completed payment (a session nobody paid is
// FailedPrecondition): the money applies to nothing and is due back.
func (r ConfirmPaymentResult) InvoiceVoided() bool {
	return strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(r.InvoiceState)), "INVOICE_STATE_") == "VOIDED"
}

// CancelSubscriptionResult is soft-cancel for ACTIVE (end of period) or hard for PENDING.
type CancelSubscriptionResult struct {
	SubscriptionID    string
	SubscriptionState string
	VoidedInvoiceID   string
}

// NopCollectionClient degrades gracefully when billing Collection is not wired.
type NopCollectionClient struct{}

func (NopCollectionClient) StartSubscription(context.Context, StartSubscriptionRequest) (StartSubscriptionResult, error) {
	return StartSubscriptionResult{}, fmt.Errorf("%w: collection client not configured", ErrGatewayUnavailable)
}

func (NopCollectionClient) ConfirmPayment(context.Context, string) (ConfirmPaymentResult, error) {
	return ConfirmPaymentResult{}, fmt.Errorf("%w: collection client not configured", ErrGatewayUnavailable)
}

func (NopCollectionClient) CancelSubscription(context.Context, string) (CancelSubscriptionResult, error) {
	return CancelSubscriptionResult{}, fmt.Errorf("%w: collection client not configured", ErrGatewayUnavailable)
}

func (NopCollectionClient) CollectPayment(context.Context, CollectPaymentRequest) (StartSubscriptionResult, error) {
	return StartSubscriptionResult{}, fmt.Errorf("%w: collection client not configured", ErrGatewayUnavailable)
}

// ValidateStartSubscriptionInput checks required fields before RPC.
func ValidateStartSubscriptionInput(in StartSubscriptionRequest) error {
	if strings.TrimSpace(in.ProfileID) == "" {
		return fmt.Errorf("profile_id required")
	}
	if strings.TrimSpace(in.PlanID) == "" {
		return fmt.Errorf("plan_id required")
	}
	if strings.TrimSpace(in.CatalogVersionID) == "" {
		return fmt.Errorf("catalog_version_id required")
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if len(cur) != 3 {
		return fmt.Errorf("currency must be ISO-4217 (3 letters)")
	}
	return nil
}

// LifecycleEventName values published by service-billing to product queues.
const (
	LifecycleCreated       = "subscription.created"
	LifecycleActivated     = "subscription.activated"
	LifecycleCancelled     = "subscription.cancelled"
	LifecycleBilled        = "subscription.billed"
	LifecyclePaymentFailed = "subscription.payment_failed"
	LifecyclePastDue       = "subscription.past_due"
	// LifecycleRefunded: one paid invoice of the subscription was refunded
	// in full (data: period_start, period_end, refund_state "full",
	// refunded_amount, currency). Partial refunds are not published.
	LifecycleRefunded = "subscription.refunded"
	// LifecycleSuspended: a card dispute (chargeback) was opened on a
	// payment of the subscription (data: reason "dispute", dispute_id,
	// invoice_id = the provider payment id). Paid access is withheld while
	// any dispute on the subscription is open.
	LifecycleSuspended = "subscription.suspended"
	// LifecycleReinstated: a dispute was closed in the payer's favour (won
	// or withdrawn); same data as LifecycleSuspended. A lost dispute is
	// published as a full LifecycleRefunded instead.
	LifecycleReinstated = "subscription.reinstated"
)

// DisputeReason is the data.reason of a suspended / reinstated event about
// a card dispute.
const DisputeReason = "dispute"

// DisputeOpenedKey is the receipt a subscription.suspended event leaves
// for one dispute: the dispute is open until DisputeClosedKey exists.
func DisputeOpenedKey(subscriptionID, disputeID string) string {
	return ReceiptKey(LifecycleSuspended, subscriptionID, disputeID)
}

// DisputeClosedKey is the receipt a subscription.reinstated event leaves
// for one dispute. It may be written before DisputeOpenedKey (events are
// delivered out of order); a dispute with it is never open.
func DisputeClosedKey(subscriptionID, disputeID string) string {
	return ReceiptKey(LifecycleReinstated, subscriptionID, disputeID)
}

// LifecycleEvent is service-billing's SubscriptionLifecycleEvent, the JSON
// payload product workers consume to mirror subscription state.
type LifecycleEvent struct {
	Event              string         `json:"event"`
	SubscriptionID     string         `json:"subscription_id"`
	ProfileID          string         `json:"profile_id"`
	PlanID             string         `json:"plan_id"`
	CatalogVersionID   string         `json:"catalog_version_id,omitempty"`
	State              string         `json:"state,omitempty"`
	Currency           string         `json:"currency,omitempty"`
	ExternalEntityID   string         `json:"external_entity_id,omitempty"`
	ExternalEntityType string         `json:"external_entity_type,omitempty"`
	InvoiceID          string         `json:"invoice_id,omitempty"`
	PartitionID        string         `json:"partition_id,omitempty"`
	TenantID           string         `json:"tenant_id,omitempty"`
	Data               map[string]any `json:"data,omitempty"`
	OccurredAt         time.Time      `json:"occurred_at"`
}

// ExternalEntityTypeSeeker tags billing subscriptions started for a
// Stawi CV job seeker (external_entity_id is the candidate id).
const ExternalEntityTypeSeeker = "stawi_cv_seeker"

// EntitlementStatus maps lifecycle events to local subscription cache values.
func EntitlementStatus(event string) string {
	switch event {
	case LifecycleActivated, LifecycleBilled:
		return "paid"
	case LifecycleCancelled:
		return "cancelled"
	case LifecyclePaymentFailed, LifecyclePastDue:
		return "past_due"
	default:
		return ""
	}
}
