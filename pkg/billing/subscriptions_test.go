package billing_test

import (
	"context"
	"errors"
	"testing"
	"time"

	collectionv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/collection/v1"
	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// tenancyCollection records the tenancy of each call's context.
type tenancyCollection struct {
	tenancies   []string
	last        *collectionv1.StartSubscriptionRequest
	lastCollect *collectionv1.CollectPaymentRequest
}

func (c *tenancyCollection) seen(ctx context.Context) {
	if t := util.GetTenancy(ctx); t != nil {
		c.tenancies = append(c.tenancies, t.GetTenantID()+"/"+t.GetPartitionID())
		return
	}
	c.tenancies = append(c.tenancies, "")
}

func (c *tenancyCollection) StartSubscription(ctx context.Context, req *collectionv1.StartSubscriptionRequest) (*collectionv1.StartSubscriptionResponse, error) {
	c.seen(ctx)
	c.last = req
	return &collectionv1.StartSubscriptionResponse{Data: &collectionv1.CollectionResult{
		PageUrl: "https://pay.test/c/s1", SessionRef: "sess_000001", InvoiceId: "inv_1", SubscriptionId: "sub_1"}}, nil
}

func (c *tenancyCollection) ConfirmPayment(ctx context.Context, _ *collectionv1.ConfirmPaymentRequest) (*collectionv1.ConfirmPaymentResponse, error) {
	c.seen(ctx)
	return &collectionv1.ConfirmPaymentResponse{Paid: true, SubscriptionId: "sub_1"}, nil
}

func (c *tenancyCollection) CancelSubscription(ctx context.Context, _ *collectionv1.CancelSubscriptionRequest) (*collectionv1.CancelSubscriptionResponse, error) {
	c.seen(ctx)
	return &collectionv1.CancelSubscriptionResponse{}, nil
}

func (c *tenancyCollection) CollectPayment(ctx context.Context, req *collectionv1.CollectPaymentRequest) (*collectionv1.CollectPaymentResponse, error) {
	c.seen(ctx)
	c.lastCollect = req
	return &collectionv1.CollectPaymentResponse{Data: &collectionv1.CollectionResult{PageUrl: "https://pay.test/c/r"}}, nil
}

type subOnlyBilling struct {
	billing.BillingAPI
	sub *billingv1.Subscription
}

func (b subOnlyBilling) GetSubscription(context.Context, *billingv1.GetSubscriptionRequest) (*billingv1.GetSubscriptionResponse, error) {
	return &billingv1.GetSubscriptionResponse{Data: b.sub}, nil
}

func TestConnectBilling_EveryCallRunsInTheProductPartition(t *testing.T) {
	t.Parallel()
	coll := &tenancyCollection{}
	cb, err := billing.NewConnectBilling(coll, nil, billing.Partition{TenantID: "t_stawi", PartitionID: "p_cv"})
	require.NoError(t, err)

	// A caller context carrying another tenancy must not leak into billing.
	ctx := util.SetTenancy(context.Background(), billing.Partition{TenantID: "t_other", PartitionID: "p_other"})
	_, err = cb.StartSubscription(ctx, billing.StartSubscriptionRequest{
		ProfileID: "prof", PlanID: "bp", CatalogVersionID: "cv", Currency: "usd",
		ExternalEntityID: "cand", ExternalEntityType: billing.ExternalEntityTypeSeeker,
		Alternatives: []billing.HostedAlternative{{MethodType: "card", Label: "Pay by card in USD (US$10)",
			URL: "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_plan=starter"}},
	})
	require.NoError(t, err)
	require.Len(t, coll.last.GetCheckoutAlternatives(), 1, "billing passes the alternative to checkout")
	require.Equal(t, "card", coll.last.GetCheckoutAlternatives()[0].GetMethodType())
	require.Equal(t, "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_plan=starter",
		coll.last.GetCheckoutAlternatives()[0].GetUrl())
	_, err = cb.ConfirmPayment(ctx, "sess_000001")
	require.NoError(t, err)
	_, err = cb.CancelSubscription(ctx, "sub_1")
	require.NoError(t, err)
	_, err = cb.CollectPayment(ctx, billing.CollectPaymentRequest{InvoiceID: "inv_2"})
	require.NoError(t, err)

	require.Equal(t, []string{"t_stawi/p_cv", "t_stawi/p_cv", "t_stawi/p_cv", "t_stawi/p_cv"}, coll.tenancies)
	require.Equal(t, "USD", coll.last.GetCurrency())
	require.Equal(t, billing.ExternalEntityTypeSeeker, coll.last.GetExternalEntityType())

	_, err = cb.GetSubscription(ctx, "sub_1")
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable, "no BillingService client")
}

func TestConnectBilling_RequiresPartition(t *testing.T) {
	t.Parallel()
	_, err := billing.NewConnectBilling(&tenancyCollection{}, nil, billing.Partition{TenantID: "t"})
	require.Error(t, err)
}

func TestConnectBilling_GetSubscriptionReadsPeriodFromData(t *testing.T) {
	t.Parallel()
	data, err := structpb.NewStruct(map[string]any{"currentPeriodEnd": "2027-01-03T10:00:00Z", "cancelAtPeriodEnd": true})
	require.NoError(t, err)
	cb, err := billing.NewConnectBilling(nil, subOnlyBilling{sub: &billingv1.Subscription{
		Id: "sub_1", State: billingv1.SubscriptionState_SUBSCRIPTION_ACTIVE, Data: data,
	}}, billing.Partition{TenantID: "t", PartitionID: "p"})
	require.NoError(t, err)
	got, err := cb.GetSubscription(context.Background(), "sub_1")
	require.NoError(t, err)
	require.Equal(t, billing.BillingStateActive, got.State)
	require.Equal(t, time.Date(2027, 1, 3, 10, 0, 0, 0, time.UTC), got.CurrentPeriodEnd)
	require.True(t, got.CancelAtPeriodEnd)
}

func TestSubscriptionCheckout_StartsBillingSubscription(t *testing.T) {
	t.Parallel()
	coll := &fakeCollection{startRes: billing.StartSubscriptionResult{
		PageURL: "https://pay.test/c/abc", SessionRef: "sess_abc12345", InvoiceID: "inv_1", SubscriptionID: "sub_1"}}
	binds := &memBindings{rows: []billing.PlanBinding{{BillingPlanID: "bp_s", PlanCode: "starter",
		CatalogVersionID: "cv_1", Currency: "USD", Current: true}}}
	sc := billing.NewSubscriptionCheckout(coll, binds, "https://stawicv.test/")
	starter, _ := billing.PlanByID(billing.PlanStarter)

	res, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", ProfileID: "prof_1", Plan: starter})
	require.NoError(t, err)
	require.Equal(t, billing.StatusRedirect, res.Status)
	require.Equal(t, "sess_abc12345", res.PromptID, "the session ref keys the ledger")
	require.Equal(t, billing.KindSubscription, res.Kind)
	require.Equal(t, "sub_1", res.SubscriptionID)
	require.Equal(t, "inv_1", res.BillingInvoiceID)

	require.Len(t, coll.starts, 1)
	in := coll.starts[0]
	require.Equal(t, "prof_1", in.ProfileID)
	require.Equal(t, "bp_s", in.PlanID)
	require.Equal(t, "cv_1", in.CatalogVersionID)
	require.Equal(t, "USD", in.Currency)
	require.Equal(t, "https://stawicv.test/dashboard/?billing=success", in.ReturnURL)
	require.Equal(t, billing.CheckoutMethods(), in.Methods)
	require.Equal(t, "cand_1", in.ExternalEntityID)
	require.Equal(t, "stawi_cv_seeker", in.ExternalEntityType)
}

func TestSubscriptionCheckout_Refusals(t *testing.T) {
	t.Parallel()
	starter, _ := billing.PlanByID(billing.PlanStarter)
	sc := billing.NewSubscriptionCheckout(&fakeCollection{}, &memBindings{}, "https://x")
	_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: starter})
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable, "plan not synced to billing yet")
	require.ErrorIs(t, err, billing.ErrPlanNotBound)

	_, err = sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: billing.ATSReportProduct()})
	require.Error(t, err, "one-time products are not subscriptions")

	coll := &fakeCollection{startErr: errors.New("billing down")}
	binds := &memBindings{rows: []billing.PlanBinding{{BillingPlanID: "bp", PlanCode: "starter", CatalogVersionID: "cv", Currency: "USD", Current: true}}}
	_, err = billing.NewSubscriptionCheckout(coll, binds, "https://x").Start(context.Background(),
		billing.CheckoutRequest{CandidateID: "c", Plan: starter})
	require.Error(t, err)
}

func TestConnectBilling_GetSubscriptionReadsSuspension(t *testing.T) {
	t.Parallel()
	data, err := structpb.NewStruct(map[string]any{"currentPeriodEnd": "2027-01-03T10:00:00Z",
		"suspendedAt": "2027-01-03T10:01:00Z", "lastRenewInvoiceID": "inv_r"})
	require.NoError(t, err)
	// SUBSCRIPTION_SUSPENDED (4) through stubs that predate it.
	cb, err := billing.NewConnectBilling(nil, subOnlyBilling{sub: &billingv1.Subscription{
		Id: "sub_1", State: billingv1.SubscriptionState(4), Data: data,
	}}, billing.Partition{TenantID: "t", PartitionID: "p"})
	require.NoError(t, err)
	got, err := cb.GetSubscription(context.Background(), "sub_1")
	require.NoError(t, err)
	require.True(t, got.Suspended())
	require.Equal(t, "inv_r", got.LastRenewInvoiceID)
	require.Equal(t, time.Date(2027, 1, 3, 10, 0, 0, 0, time.UTC), got.CurrentPeriodEnd)
}

func TestIsSuspendedState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		state, suspendedAt string
		want               bool
	}{
		{"SUSPENDED", "", true},
		{"SUBSCRIPTION_SUSPENDED", "", true},
		{"4", "", true},
		{"MYSTERY", "2027-01-03T10:01:00Z", true},
		{"MYSTERY", "", false},
		{"ACTIVE", "2027-01-03T10:01:00Z", false},
		{"ACTIVE", "", false},
		{"PENDING", "", false},
		{"CANCELLED", "2027-01-03T10:01:00Z", false},
		{"EXPIRED", "", false},
	}
	for _, tc := range tests {
		require.Equal(t, tc.want, billing.IsSuspendedState(tc.state, tc.suspendedAt), "%q/%q", tc.state, tc.suspendedAt)
	}
}

type notFoundBilling struct{ billing.BillingAPI }

func (notFoundBilling) GetSubscription(context.Context, *billingv1.GetSubscriptionRequest) (*billingv1.GetSubscriptionResponse, error) {
	return nil, connect.NewError(connect.CodeNotFound, "no such subscription")
}

type notFoundCollection struct{ tenancyCollection }

func (*notFoundCollection) CancelSubscription(context.Context, *collectionv1.CancelSubscriptionRequest) (*collectionv1.CancelSubscriptionResponse, error) {
	return nil, connect.NewError(connect.CodeNotFound, "no such subscription")
}

// Billing's NotFound for a subscription is ErrSubscriptionNotFound, never
// the checkout ledger's ErrNotFound.
func TestConnectBilling_SubscriptionNotFound(t *testing.T) {
	t.Parallel()
	cb, err := billing.NewConnectBilling(&notFoundCollection{}, notFoundBilling{}, billing.Partition{TenantID: "t", PartitionID: "p"})
	require.NoError(t, err)
	_, err = cb.GetSubscription(context.Background(), "sub_1")
	require.ErrorIs(t, err, billing.ErrSubscriptionNotFound)
	require.NotErrorIs(t, err, billing.ErrNotFound)
	_, err = cb.CancelSubscription(context.Background(), "sub_1")
	require.ErrorIs(t, err, billing.ErrSubscriptionNotFound)
	require.True(t, billing.CancelDone(err))
}

// CollectPayment hands the product's alternatives to billing as
// checkout_alternatives, and sends none when there are none.
func TestConnectBilling_CollectPaymentPassesAlternatives(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		alts []billing.HostedAlternative
		want []*collectionv1.CheckoutAlternative
	}{
		{name: "none"},
		{
			name: "card in USD",
			alts: []billing.HostedAlternative{{MethodType: "card", Label: "Pay by card in USD (US$2)", URL: "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_ref=chk_1"}},
			want: []*collectionv1.CheckoutAlternative{{MethodType: "card", Label: "Pay by card in USD (US$2)", Url: "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_ref=chk_1"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			coll := &tenancyCollection{}
			cb, err := billing.NewConnectBilling(coll, nil, billing.Partition{TenantID: "t", PartitionID: "p"})
			require.NoError(t, err)

			_, err = cb.CollectPayment(context.Background(), billing.CollectPaymentRequest{
				InvoiceID: "inv_1", ReturnURL: "https://stawicv.com/r", Methods: []string{"mpesa"}, Alternatives: tt.alts,
			})

			require.NoError(t, err)
			require.NotNil(t, coll.lastCollect)
			require.Equal(t, "inv_1", coll.lastCollect.GetInvoiceId())
			require.Equal(t, []string{"mpesa"}, coll.lastCollect.GetMethods())
			got := coll.lastCollect.GetCheckoutAlternatives()
			require.Len(t, got, len(tt.want))
			for i := range tt.want {
				require.True(t, proto.Equal(tt.want[i], got[i]), "alternative %d: want %v, got %v", i, tt.want[i], got[i])
			}
		})
	}
}
