package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/billing/connectrpc/go/v2/collection/v1/collectionv1connect"
	"buf.build/gen/go/antinvestor/billing/connectrpc/go/v2/v1/billingv1connect"
	collectionv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/collection/v1"
	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"
)

// Partition is the tenancy partition the product's billing records live in
// (the Stawi CV partition). service-billing adopts the X-Tenant-Id /
// X-Partition-Id headers of an internal service account, and the common
// partition interceptor sends them from the context tenancy set here, so
// subscriptions, invoices and their checkout sessions land in the product
// partition whatever tenancy the caller's context carries.
type Partition struct {
	TenantID    string
	PartitionID string
}

// Validate reports whether both ids are set.
func (p Partition) Validate() error {
	if strings.TrimSpace(p.TenantID) == "" || strings.TrimSpace(p.PartitionID) == "" {
		return errors.New("billing: tenant and partition are required")
	}
	return nil
}

func (p Partition) GetTenantID() string    { return strings.TrimSpace(p.TenantID) }
func (p Partition) GetPartitionID() string { return strings.TrimSpace(p.PartitionID) }
func (p Partition) GetAccessID() string    { return "" }

func (p Partition) ctx(ctx context.Context) context.Context { return util.SetTenancy(ctx, p) }

// BillingSubscription is the part of a service-billing subscription the
// product mirrors.
type BillingSubscription struct {
	ID               string
	ProfileID        string
	PlanID           string
	CatalogVersionID string
	// State is ACTIVE, PENDING, CANCELLED, EXPIRED or SUSPENDED (read as
	// "4" through stubs that predate it).
	State string
	// CurrentPeriodEnd is the end of the paid period (zero when unknown).
	// While suspended it is the period that ended unpaid.
	CurrentPeriodEnd  time.Time
	CancelAtPeriodEnd bool
	// SuspendedAt is when billing suspended the subscription at the end of
	// an unpaid period ("" when it is not suspended).
	SuspendedAt string
	// LastRenewInvoiceID is the outstanding renewal invoice while
	// suspended: the one the payer settles to reactivate.
	LastRenewInvoiceID string
}

// Suspended reports whether billing suspended the subscription (its period
// ended without a renewal; paying the renewal reactivates it). The state
// decides when it is one of the four the product knows; an unknown state
// is suspended when billing says SUSPENDED (or its enum number, 4, through
// older stubs) or stamped suspendedAt.
func (s BillingSubscription) Suspended() bool {
	return IsSuspendedState(s.State, s.SuspendedAt)
}

// IsSuspendedState applies the Suspended rule to a raw billing state (any
// of "SUSPENDED", "SUBSCRIPTION_SUSPENDED", "4") and its suspendedAt.
func IsSuspendedState(state, suspendedAt string) bool {
	switch st := subscriptionState(state); st {
	case BillingStateSuspended, billingStateSuspendedNumber:
		return true
	case BillingStateActive, BillingStatePending, BillingStateCancelled, BillingStateExpired:
		return false
	default:
		return strings.TrimSpace(suspendedAt) != ""
	}
}

// Billing subscription states (billing.v1.SubscriptionState, short form).
const (
	BillingStateActive    = "ACTIVE"
	BillingStatePending   = "PENDING"
	BillingStateCancelled = "CANCELLED"
	BillingStateExpired   = "EXPIRED"
	BillingStateSuspended = "SUSPENDED"
	// billingStateSuspendedNumber is SUBSCRIPTION_SUSPENDED (4) as stubs
	// that predate it print it.
	billingStateSuspendedNumber = "4"
)

// ErrSubscriptionNotFound means billing has no such subscription
// (GetSubscription or CancelSubscription answered NotFound). It is not the
// checkout ledger's ErrNotFound.
var ErrSubscriptionNotFound = errors.New("billing: subscription not found")

// SubscriptionReader reads billing subscriptions (BillingService).
type SubscriptionReader interface {
	GetSubscription(ctx context.Context, id string) (BillingSubscription, error)
}

// CatalogAdmin is the BillingService surface the catalog sync uses.
type CatalogAdmin interface {
	CreateCatalogVersion(ctx context.Context, req *billingv1.CreateCatalogVersionRequest) (*billingv1.CreateCatalogVersionResponse, error)
	GetCatalogVersion(ctx context.Context, req *billingv1.GetCatalogVersionRequest) (*billingv1.GetCatalogVersionResponse, error)
	PublishCatalogVersion(ctx context.Context, req *billingv1.PublishCatalogVersionRequest) (*billingv1.PublishCatalogVersionResponse, error)
	CreatePlan(ctx context.Context, req *billingv1.CreatePlanRequest) (*billingv1.CreatePlanResponse, error)
	CreateComponent(ctx context.Context, req *billingv1.CreateComponentRequest) (*billingv1.CreateComponentResponse, error)
	CreateTier(ctx context.Context, req *billingv1.CreateTierRequest) (*billingv1.CreateTierResponse, error)
}

// BillingAPI is the BillingService surface this package uses.
type BillingAPI interface {
	CatalogAdmin
	GetSubscription(ctx context.Context, req *billingv1.GetSubscriptionRequest) (*billingv1.GetSubscriptionResponse, error)
	CreateInvoice(ctx context.Context, req *billingv1.CreateInvoiceRequest) (*billingv1.CreateInvoiceResponse, error)
	SearchInvoices(ctx context.Context, req *commonv1.SearchRequest) (billingv1connect.BillingServiceSearchInvoicesClientStream, error)
	SearchReceipts(ctx context.Context, req *commonv1.SearchRequest) (billingv1connect.BillingServiceSearchReceiptsClientStream, error)
	VoidInvoice(ctx context.Context, req *billingv1.VoidInvoiceRequest) (*billingv1.VoidInvoiceResponse, error)
}

var (
	_ BillingAPI    = (billingv1connect.BillingServiceClient)(nil)
	_ CollectionAPI = (collectionv1connect.CollectionServiceClient)(nil)
)

// CollectionAPI is the CollectionService surface this package uses.
type CollectionAPI interface {
	StartSubscription(ctx context.Context, req *collectionv1.StartSubscriptionRequest) (*collectionv1.StartSubscriptionResponse, error)
	ConfirmPayment(ctx context.Context, req *collectionv1.ConfirmPaymentRequest) (*collectionv1.ConfirmPaymentResponse, error)
	CancelSubscription(ctx context.Context, req *collectionv1.CancelSubscriptionRequest) (*collectionv1.CancelSubscriptionResponse, error)
	CollectPayment(ctx context.Context, req *collectionv1.CollectPaymentRequest) (*collectionv1.CollectPaymentResponse, error)
}

// ConnectBilling adapts the service-billing Connect clients to the
// product surfaces (CollectionClient, SubscriptionReader, CatalogAdmin),
// running every call in the product partition.
type ConnectBilling struct {
	collection CollectionAPI
	billing    BillingAPI
	partition  Partition
}

// NewConnectBilling wraps the Connect clients. Either client may be nil;
// the methods that need it then return ErrGatewayUnavailable.
func NewConnectBilling(collection CollectionAPI, billing BillingAPI, partition Partition) (*ConnectBilling, error) {
	if err := partition.Validate(); err != nil {
		return nil, err
	}
	return &ConnectBilling{collection: collection, billing: billing, partition: partition}, nil
}

var (
	_ CollectionClient   = (*ConnectBilling)(nil)
	_ SubscriptionReader = (*ConnectBilling)(nil)
)

func (c *ConnectBilling) needCollection() error {
	if c == nil || c.collection == nil {
		return fmt.Errorf("%w: billing collection client not configured", ErrGatewayUnavailable)
	}
	return nil
}

func (c *ConnectBilling) needBilling() error {
	if c == nil || c.billing == nil {
		return fmt.Errorf("%w: billing client not configured", ErrGatewayUnavailable)
	}
	return nil
}

// StartSubscription implements CollectionClient.
func (c *ConnectBilling) StartSubscription(ctx context.Context, in StartSubscriptionRequest) (StartSubscriptionResult, error) {
	if err := c.needCollection(); err != nil {
		return StartSubscriptionResult{}, err
	}
	if err := ValidateStartSubscriptionInput(in); err != nil {
		return StartSubscriptionResult{}, fmt.Errorf("billing: start subscription: %w", err)
	}
	resp, err := c.collection.StartSubscription(c.partition.ctx(ctx), &collectionv1.StartSubscriptionRequest{
		ProfileId:            in.ProfileID,
		PlanId:               in.PlanID,
		CatalogVersionId:     in.CatalogVersionID,
		Currency:             strings.ToUpper(strings.TrimSpace(in.Currency)),
		ReturnUrl:            in.ReturnURL,
		PayerDisplayName:     in.PayerDisplayName,
		Methods:              in.Methods,
		ExternalEntityId:     in.ExternalEntityID,
		ExternalEntityType:   in.ExternalEntityType,
		IntegrationRouteId:   in.IntegrationRouteID,
		Metadata:             in.Metadata,
		CheckoutAlternatives: checkoutAlternatives(in.Alternatives),
	})
	if err != nil {
		return StartSubscriptionResult{}, fmt.Errorf("billing: start subscription: %w", err)
	}
	d := resp.GetData()
	return StartSubscriptionResult{
		PageURL:         d.GetPageUrl(),
		SessionRef:      d.GetSessionRef(),
		InvoiceID:       d.GetInvoiceId(),
		SubscriptionID:  d.GetSubscriptionId(),
		AlreadyComplete: d.GetAlreadyComplete(),
	}, nil
}

// ConfirmPayment implements CollectionClient.
func (c *ConnectBilling) ConfirmPayment(ctx context.Context, sessionRef string) (ConfirmPaymentResult, error) {
	if err := c.needCollection(); err != nil {
		return ConfirmPaymentResult{}, err
	}
	resp, err := c.collection.ConfirmPayment(c.partition.ctx(ctx), &collectionv1.ConfirmPaymentRequest{SessionRef: sessionRef})
	if err != nil {
		return ConfirmPaymentResult{}, fmt.Errorf("billing: confirm payment %s: %w", sessionRef, err)
	}
	return ConfirmPaymentResult{
		InvoiceID:         resp.GetInvoiceId(),
		InvoiceState:      resp.GetInvoiceState(),
		SubscriptionID:    resp.GetSubscriptionId(),
		SubscriptionState: resp.GetSubscriptionState(),
		Paid:              resp.GetPaid(),
	}, nil
}

// CancelSubscription implements CollectionClient: an ACTIVE subscription
// is cancelled at the end of its period, a PENDING one at once.
func (c *ConnectBilling) CancelSubscription(ctx context.Context, subscriptionID string) (CancelSubscriptionResult, error) {
	if err := c.needCollection(); err != nil {
		return CancelSubscriptionResult{}, err
	}
	resp, err := c.collection.CancelSubscription(c.partition.ctx(ctx), &collectionv1.CancelSubscriptionRequest{SubscriptionId: subscriptionID})
	if connect.CodeOf(err) == connect.CodeNotFound {
		return CancelSubscriptionResult{}, fmt.Errorf("billing: cancel subscription %s: %w: %w", subscriptionID, ErrSubscriptionNotFound, err)
	}
	if err != nil {
		return CancelSubscriptionResult{}, fmt.Errorf("billing: cancel subscription %s: %w", subscriptionID, err)
	}
	return CancelSubscriptionResult{
		SubscriptionID:    resp.GetSubscriptionId(),
		SubscriptionState: resp.GetSubscriptionState(),
		VoidedInvoiceID:   resp.GetVoidedInvoiceId(),
	}, nil
}

// CollectPayment implements CollectionClient: opens the hosted checkout
// page for an issued (renewal) invoice.
func (c *ConnectBilling) CollectPayment(ctx context.Context, in CollectPaymentRequest) (StartSubscriptionResult, error) {
	if err := c.needCollection(); err != nil {
		return StartSubscriptionResult{}, err
	}
	resp, err := c.collection.CollectPayment(c.partition.ctx(ctx), &collectionv1.CollectPaymentRequest{
		InvoiceId:            in.InvoiceID,
		ReturnUrl:            in.ReturnURL,
		Methods:              in.Methods,
		CheckoutAlternatives: checkoutAlternativesToProto(in.Alternatives),
	})
	if err != nil {
		return StartSubscriptionResult{}, fmt.Errorf("billing: collect payment %s: %w", in.InvoiceID, err)
	}
	d := resp.GetData()
	return StartSubscriptionResult{
		PageURL:         d.GetPageUrl(),
		SessionRef:      d.GetSessionRef(),
		InvoiceID:       d.GetInvoiceId(),
		SubscriptionID:  d.GetSubscriptionId(),
		AlreadyComplete: d.GetAlreadyComplete(),
	}, nil
}

// checkoutAlternativesToProto maps hosted alternatives onto
// CollectPaymentRequest.checkout_alternatives (nil when there are none).
func checkoutAlternativesToProto(alts []HostedAlternative) []*collectionv1.CheckoutAlternative {
	if len(alts) == 0 {
		return nil
	}
	out := make([]*collectionv1.CheckoutAlternative, 0, len(alts))
	for _, a := range alts {
		out = append(out, &collectionv1.CheckoutAlternative{MethodType: a.MethodType, Label: a.Label, Url: a.URL})
	}
	return out
}

// GetSubscription implements SubscriptionReader.
func (c *ConnectBilling) GetSubscription(ctx context.Context, id string) (BillingSubscription, error) {
	if err := c.needBilling(); err != nil {
		return BillingSubscription{}, err
	}
	resp, err := c.billing.GetSubscription(c.partition.ctx(ctx), &billingv1.GetSubscriptionRequest{Id: id})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return BillingSubscription{}, fmt.Errorf("billing: subscription %s: %w: %w", id, ErrSubscriptionNotFound, err)
		}
		return BillingSubscription{}, fmt.Errorf("billing: get subscription %s: %w", id, err)
	}
	return subscriptionFromProto(resp.GetData()), nil
}

// Catalog returns the BillingService catalog surface in the product
// partition (the catalog sync's client).
func (c *ConnectBilling) Catalog() CatalogAdmin {
	if c == nil || c.billing == nil {
		return nil
	}
	return partitionCatalog{next: c.billing, p: c.partition}
}

type partitionCatalog struct {
	next BillingAPI
	p    Partition
}

func (c partitionCatalog) CreateCatalogVersion(ctx context.Context, req *billingv1.CreateCatalogVersionRequest) (*billingv1.CreateCatalogVersionResponse, error) {
	return c.next.CreateCatalogVersion(c.p.ctx(ctx), req)
}

func (c partitionCatalog) GetCatalogVersion(ctx context.Context, req *billingv1.GetCatalogVersionRequest) (*billingv1.GetCatalogVersionResponse, error) {
	return c.next.GetCatalogVersion(c.p.ctx(ctx), req)
}

func (c partitionCatalog) PublishCatalogVersion(ctx context.Context, req *billingv1.PublishCatalogVersionRequest) (*billingv1.PublishCatalogVersionResponse, error) {
	return c.next.PublishCatalogVersion(c.p.ctx(ctx), req)
}

func (c partitionCatalog) CreatePlan(ctx context.Context, req *billingv1.CreatePlanRequest) (*billingv1.CreatePlanResponse, error) {
	return c.next.CreatePlan(c.p.ctx(ctx), req)
}

func (c partitionCatalog) CreateComponent(ctx context.Context, req *billingv1.CreateComponentRequest) (*billingv1.CreateComponentResponse, error) {
	return c.next.CreateComponent(c.p.ctx(ctx), req)
}

func (c partitionCatalog) CreateTier(ctx context.Context, req *billingv1.CreateTierRequest) (*billingv1.CreateTierResponse, error) {
	return c.next.CreateTier(c.p.ctx(ctx), req)
}

func subscriptionFromProto(s *billingv1.Subscription) BillingSubscription {
	out := BillingSubscription{
		ID:               s.GetId(),
		ProfileID:        s.GetProfileId(),
		PlanID:           s.GetPlanId(),
		CatalogVersionID: s.GetCatalogVersionId(),
		State:            strings.TrimPrefix(s.GetState().String(), "SUBSCRIPTION_"),
	}
	data := s.GetData().AsMap()
	out.CurrentPeriodEnd = periodEndFromData(data)
	out.CancelAtPeriodEnd = boolFromData(data, "cancelAtPeriodEnd")
	out.SuspendedAt = stringFromData(data, "suspendedAt")
	out.LastRenewInvoiceID = stringFromData(data, "lastRenewInvoiceID")
	return out
}

// periodEndFromData reads billing's currentPeriodEnd (RFC3339) from a
// subscription's data; zero when absent or malformed.
func periodEndFromData(data map[string]any) time.Time {
	return timeFromData(data, "currentPeriodEnd")
}

// timeFromData reads an RFC3339 time at key; zero when absent or malformed.
func timeFromData(data map[string]any, key string) time.Time {
	raw, _ := data[key].(string)
	if strings.TrimSpace(raw) == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func boolFromData(data map[string]any, key string) bool {
	switch v := data[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	default:
		return false
	}
}

func stringFromData(data map[string]any, key string) string {
	v, _ := data[key].(string)
	return strings.TrimSpace(v)
}

// structOf builds a protobuf Struct from string metadata.
func structOf(m map[string]string) *structpb.Struct {
	fields := make(map[string]any, len(m))
	for k, v := range m {
		fields[k] = v
	}
	s, err := structpb.NewStruct(fields)
	if err != nil {
		return nil
	}
	return s
}

func checkoutAlternatives(in []HostedAlternative) []*collectionv1.CheckoutAlternative {
	out := make([]*collectionv1.CheckoutAlternative, 0, len(in))
	for _, a := range in {
		out = append(out, &collectionv1.CheckoutAlternative{MethodType: a.MethodType, Label: a.Label, Url: a.URL})
	}
	return out
}
