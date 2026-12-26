package billing_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/billing/connectrpc/go/v2/v1/billingv1connect"
	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// fakeInvoices records the billing invoice calls of the gateway.
type fakeInvoices struct {
	mu         sync.Mutex
	creates    []billing.InvoiceRequest
	createErr  error
	collects   []billing.CollectPaymentRequest
	collect    billing.StartSubscriptionResult
	collectErr error
	voids      []string
	voidErr    error
	// existing are invoices billing already holds, by source ref.
	existing map[string]billing.Invoice
}

func (f *fakeInvoices) VoidInvoice(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.voids = append(f.voids, id)
	return f.voidErr
}

func (f *fakeInvoices) CreateInvoice(_ context.Context, in billing.InvoiceRequest) (billing.Invoice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, in)
	if f.createErr != nil {
		return billing.Invoice{}, f.createErr
	}
	if inv, ok := f.existing[in.SourceRef]; ok {
		return inv, nil
	}
	return billing.Invoice{ID: "inv_" + in.SourceRef, State: billing.InvoiceStateIssued, TotalMinor: in.AmountMinor}, nil
}

func (f *fakeInvoices) CollectPayment(_ context.Context, in billing.CollectPaymentRequest) (billing.StartSubscriptionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collects = append(f.collects, in)
	return f.collect, f.collectErr
}

func TestPaymentGateway_InvoicesOneTimePurchaseBeforeCollecting(t *testing.T) {
	t.Parallel()
	post, ok := billing.PostingProductByID("post_14d_x5")
	require.True(t, ok)
	for name, tc := range map[string]struct {
		plan       billing.Plan
		sourceType string
		itemType   string
		returnPath string // path + query before the purchase id
	}{
		"ats report": {billing.ATSReportProduct(), billing.SourceATSReport, "cv_report", "/dashboard/#cv?ats_report="},
		"job post":   {post.Plan, billing.SourceJobPost, "job_post", "/post-job/?payment="},
		"pass":       {proPlan(t), billing.SourcePass, "pass", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inv := &fakeInvoices{collect: billing.StartSubscriptionResult{
				PageURL: "https://pay.stawi.org/c/sess_9", SessionRef: "sess_9", InvoiceID: "inv_x"}}
			fc := &fakeCheckout{}
			g := billing.NewPaymentGatewayWithCheckout(nil, fc, billing.GatewayOptions{
				PublicSiteURL: "https://stawicv.com", CheckoutPublicBaseURL: "https://stawicv.com/pay", Invoices: inv,
			})

			res, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
				CandidateID: "cand_1", ProfileID: "prof_1", Plan: tc.plan, Country: "KE", Price: priceIn(t, tc.plan, "KE", "USD"),
			})
			require.NoError(t, err)

			require.Equal(t, billing.StatusRedirect, res.Status)
			require.Equal(t, billing.KindInvoice, res.Kind)
			require.True(t, res.SinglePayable, "USD is card-only and may start directly")
			require.True(t, strings.HasPrefix(res.PromptID, "chk_"), "the purchase id stays the ledger and poll key")
			require.Equal(t, "sess_9", res.BillingSessionRef)
			require.Equal(t, "https://pay.stawi.org/c/sess_9", res.RedirectURL)
			require.Empty(t, fc.last.OrderRef, "no session is opened on the checkout service directly")

			require.Len(t, inv.creates, 1)
			in := inv.creates[0]
			require.Equal(t, tc.sourceType, in.SourceType)
			require.Equal(t, res.PromptID, in.SourceRef, "the purchase id is the invoice's source_ref")
			require.Equal(t, "prof_1", in.ProfileID)
			require.Equal(t, "USD", in.Currency)
			require.Equal(t, tc.itemType, in.ItemType)
			require.Equal(t, string(tc.plan.ID), in.ItemRef)
			price := priceIn(t, tc.plan, "KE", "USD")
			require.Equal(t, price.AmountMinor, in.AmountMinor)
			require.Equal(t, price.AmountMinor, res.AmountMinor)
			require.Equal(t, "inv_"+res.PromptID, res.BillingInvoiceID)

			require.Len(t, inv.collects, 1)
			col := inv.collects[0]
			require.Equal(t, res.BillingInvoiceID, col.InvoiceID, "checkout is opened for the invoice just raised")
			require.Equal(t, price.Methods, col.Methods)
			require.Equal(t, "https://stawicv.com/pay", col.PublicBaseURL)
			ret, err := url.Parse(col.ReturnURL)
			require.NoError(t, err)
			require.Equal(t, "stawicv.com", ret.Host)
			if tc.returnPath != "" {
				require.Equal(t, "https://stawicv.com"+tc.returnPath+res.PromptID, col.ReturnURL)
			} else {
				require.Equal(t, res.PromptID, ret.Query().Get("prompt_id"), "the dashboard polls the purchase id")
			}
		})
	}
}

func TestPaymentGateway_InvoiceCheckoutFailures(t *testing.T) {
	t.Parallel()
	report := billing.ATSReportProduct()
	newGateway := func(inv *fakeInvoices) billing.Gateway {
		return billing.NewPaymentGatewayWithCheckout(nil, &fakeCheckout{}, billing.GatewayOptions{
			PublicSiteURL: "https://stawicv.com", Invoices: inv,
		})
	}

	inv := &fakeInvoices{createErr: errors.New("billing down")}
	_, err := newGateway(inv).CreateCheckout(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: report})
	require.Error(t, err)
	require.Empty(t, inv.collects, "nothing is collected without an invoice")

	require.Empty(t, inv.voids, "no invoice, nothing to void")

	inv = &fakeInvoices{collectErr: errors.New("checkout down")}
	_, err = newGateway(inv).CreateCheckout(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: report})
	require.Error(t, err)
	require.Len(t, inv.voids, 1, "the invoice of a checkout that never opened is voided")
	require.Equal(t, "inv_"+inv.creates[0].SourceRef, inv.voids[0])

	inv = &fakeInvoices{collectErr: errors.New("checkout down"), voidErr: errors.New("billing down")}
	_, err = newGateway(inv).CreateCheckout(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: report})
	require.EqualError(t, err, "checkout down", "a failed void does not mask the checkout error")

	inv = &fakeInvoices{collect: billing.StartSubscriptionResult{AlreadyComplete: true}}
	res, err := newGateway(inv).CreateCheckout(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: report})
	require.NoError(t, err)
	require.Equal(t, billing.StatusFailed, res.Status, "a priced purchase needs a checkout page")
	require.NotEmpty(t, res.Error)
	require.Empty(t, inv.voids, "a settled invoice is never voided")

	inv = &fakeInvoices{collect: billing.StartSubscriptionResult{InvoiceID: "x"}}
	res, err = newGateway(inv).CreateCheckout(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: report})
	require.NoError(t, err)
	require.Equal(t, billing.StatusFailed, res.Status)
	require.Len(t, inv.voids, 1, "an invoice billing opened no page for is voided")
}

// billingServer is a BillingService that keeps invoices by source, as
// billing does, so a retried CreateInvoice returns the same invoice.
type billingServer struct {
	billingv1connect.UnimplementedBillingServiceHandler
	mu       sync.Mutex
	bySource map[string]*billingv1.Invoice
	requests []*billingv1.CreateInvoiceRequest
	searches []string
	invoices []*billingv1.Invoice
	receipts []*billingv1.Receipt
	voided   []string
}

func (s *billingServer) VoidInvoice(_ context.Context, req *billingv1.VoidInvoiceRequest) (*billingv1.VoidInvoiceResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.voided = append(s.voided, req.GetId())
	return &billingv1.VoidInvoiceResponse{}, nil
}

func (s *billingServer) CreateInvoice(_ context.Context, req *billingv1.CreateInvoiceRequest) (*billingv1.CreateInvoiceResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	key := req.GetSourceType() + "/" + req.GetSourceRef()
	if inv, ok := s.bySource[key]; ok {
		return &billingv1.CreateInvoiceResponse{Data: inv, Created: false}, nil
	}
	inv := &billingv1.Invoice{
		Id: "inv_" + util.IDString(), InvoiceNumber: "INV-2026-000001", State: billingv1.InvoiceState_INVOICE_ISSUED,
		Currency: req.GetCurrency(), TotalAmount: req.GetLines()[0].GetUnitPrice(),
		SourceType: req.GetSourceType(), SourceRef: req.GetSourceRef(),
	}
	s.bySource[key] = inv
	return &billingv1.CreateInvoiceResponse{Data: inv, Created: true}, nil
}

func (s *billingServer) SearchInvoices(_ context.Context, req *commonv1.SearchRequest, stream billingv1connect.BillingServiceSearchInvoicesServerStream) error {
	s.mu.Lock()
	s.searches = append(s.searches, req.GetQuery())
	s.mu.Unlock()
	// Two batches, as billing streams them.
	for _, inv := range s.invoices {
		if err := stream.Send(&billingv1.SearchInvoicesResponse{Data: []*billingv1.Invoice{inv}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *billingServer) SearchReceipts(_ context.Context, _ *commonv1.SearchRequest, stream billingv1connect.BillingServiceSearchReceiptsServerStream) error {
	return stream.Send(&billingv1.SearchReceiptsResponse{Data: s.receipts})
}

func connectBilling(t *testing.T, srv *billingServer) *billing.ConnectBilling {
	t.Helper()
	cs := connect.NewServer()
	billingv1connect.RegisterBillingServiceHandler(cs, srv)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, cs)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	cli := billingv1connect.NewBillingServiceClient(connect.NewClient(connecthttp.NewTransport(hs.Client(), hs.URL)))
	cb, err := billing.NewConnectBilling(nil, cli, billing.Partition{TenantID: "t_stawi", PartitionID: "p_cv"})
	require.NoError(t, err)
	return cb
}

func TestConnectBilling_CreateInvoiceIssuesOneLineAndIsIdempotent(t *testing.T) {
	t.Parallel()
	srv := &billingServer{bySource: map[string]*billingv1.Invoice{}}
	cb := connectBilling(t, srv)
	in := billing.InvoiceRequest{
		SourceType: billing.SourceATSReport, SourceRef: "chk_abc", ProfileID: "prof_1", Currency: "kes",
		Description: "Stawi CV ATS report", ItemType: "cv_report", ItemRef: "ats_report", AmountMinor: 26050,
		Data: map[string]string{"candidate_id": "cand_1"},
	}

	first, err := cb.CreateInvoice(context.Background(), in)
	require.NoError(t, err)
	again, err := cb.CreateInvoice(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID, "a retry with the same source returns the invoice already raised")
	require.Equal(t, "INV-2026-000001", first.Number)
	require.Equal(t, billing.InvoiceStateIssued, first.State)
	require.Equal(t, int64(26050), first.TotalMinor)

	require.Len(t, srv.requests, 2)
	req := srv.requests[0]
	require.Equal(t, "KES", req.GetCurrency())
	require.Equal(t, "prof_1", req.GetProfileId())
	require.True(t, req.GetIssue(), "issued at once: it is paid right away")
	require.True(t, req.GetDeliver(), "billing sends the receipt; the product sends none of its own")
	require.Zero(t, req.GetPaymentTermsDays(), "due at once")
	require.Equal(t, "false", req.GetData().GetFields()["deliver_invoice"].GetStringValue(),
		"billing sends the receipt, not the invoice")
	require.Len(t, req.GetLines(), 1)
	line := req.GetLines()[0]
	require.Equal(t, "1", line.GetQuantity())
	require.Equal(t, int64(260), line.GetUnitPrice().GetUnits())
	require.Equal(t, int32(500_000_000), line.GetUnitPrice().GetNanos())
	require.Equal(t, "KES", line.GetUnitPrice().GetCurrencyCode())
	require.Equal(t, "cv_report", line.GetItemType())
	require.Equal(t, "ats_report", line.GetItemRef())
	require.Equal(t, "cand_1", req.GetData().GetFields()["candidate_id"].GetStringValue())
}

func TestConnectBilling_CreateInvoiceRefusesBadInput(t *testing.T) {
	t.Parallel()
	srv := &billingServer{bySource: map[string]*billingv1.Invoice{}}
	cb := connectBilling(t, srv)
	for name, in := range map[string]billing.InvoiceRequest{
		"no source ref":  {SourceType: billing.SourcePass, Currency: "USD", AmountMinor: 100},
		"zero amount":    {SourceType: billing.SourcePass, SourceRef: "chk_1", Currency: "USD"},
		"bad currency":   {SourceType: billing.SourcePass, SourceRef: "chk_1", Currency: "US", AmountMinor: 100},
		"no source type": {SourceRef: "chk_1", Currency: "USD", AmountMinor: 100},
	} {
		_, err := cb.CreateInvoice(context.Background(), in)
		require.Error(t, err, name)
	}
	require.Empty(t, srv.requests)

	noBilling, err := billing.NewConnectBilling(&tenancyCollection{}, nil, billing.Partition{TenantID: "t", PartitionID: "p"})
	require.NoError(t, err)
	_, err = noBilling.CreateInvoice(context.Background(), billing.InvoiceRequest{})
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
	_, _, err = noBilling.CustomerInvoices(context.Background(), "prof_1", 10)
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
}

func TestConnectBilling_CustomerInvoicesReadsInvoicesAndReceipts(t *testing.T) {
	t.Parallel()
	older := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	srv := &billingServer{
		invoices: []*billingv1.Invoice{
			{Id: "inv_old", InvoiceNumber: "INV-1", State: billingv1.InvoiceState_INVOICE_PAID, Currency: "USD",
				TotalAmount: &commonv1.Money{CurrencyCode: "USD", Units: 10}, IssuedAt: timestamppb.New(older)},
			{Id: "inv_new", InvoiceNumber: "INV-2", State: billingv1.InvoiceState_INVOICE_ISSUED, Currency: "USD",
				TotalAmount: &commonv1.Money{CurrencyCode: "USD", Units: 2, Nanos: 990_000_000}, IssuedAt: timestamppb.New(newer),
				HostedUrl: "https://bill.test/d/invoice/t2", SourceType: billing.SourcePass, SourceRef: "chk_2"},
		},
		receipts: []*billingv1.Receipt{{Id: "rct_1", ReceiptNumber: "RCT-1", InvoiceId: "inv_old",
			Amount: &commonv1.Money{CurrencyCode: "USD", Units: 10}, PaidAt: timestamppb.New(older),
			HostedUrl: "https://bill.test/d/receipt/t1"}},
	}
	cb := connectBilling(t, srv)

	invoices, receipts, err := cb.CustomerInvoices(context.Background(), "prof_\"1", 500)
	require.NoError(t, err)
	require.Len(t, invoices, 2)
	require.Equal(t, "inv_new", invoices[0].ID, "newest first")
	require.Equal(t, int64(299), invoices[0].TotalMinor)
	require.Equal(t, billing.InvoiceStateIssued, invoices[0].State)
	require.Equal(t, "https://bill.test/d/invoice/t2", invoices[0].HostedURL)
	require.Equal(t, billing.InvoiceStatePaid, invoices[1].State)
	require.Len(t, receipts, 1)
	require.Equal(t, "RCT-1", receipts[0].Number)
	require.Equal(t, "inv_old", receipts[0].InvoiceID)
	require.Equal(t, int64(1000), receipts[0].AmountMinor)
	require.Equal(t, "https://bill.test/d/receipt/t1", receipts[0].HostedURL)

	require.Len(t, srv.searches, 1)
	require.JSONEq(t, `{"size":100,"query":{"must":{"fields":[{"profile_id":{"eq":"prof_\"1"}}]}}}`, srv.searches[0],
		"filtered on the profile, the id quoted, the size capped")

	none, _, err := cb.CustomerInvoices(context.Background(), " ", 10)
	require.NoError(t, err)
	require.Empty(t, none, "no profile, no search")
}

// Invoiced purchases are confirmed with billing before they are fulfilled.
func TestActivator_InvoicedPurchaseConfirmsWithBillingBeforeFulfilling(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_r"] = billing.Checkout{
		PromptID: "chk_r", CandidateID: "c", PlanID: string(billing.ProductATSReport), Status: billing.StatusPending,
		Kind: billing.KindInvoice, BillingInvoiceID: "inv_r", BillingSessionRef: "sess_r",
	}
	coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{InvoiceID: "inv_r", InvoiceState: "PAID", Paid: true}}
	ful := &countingFulfiller{}
	act := billing.NewActivator(store, &fakeActivator{}).WithOneTimeFulfiller(ful).WithInvoices(coll)

	for range 3 { // status poll, webhook, reconciler
		require.NoError(t, act.Activate(context.Background(), "chk_r", billing.StatusPaid, "", ""))
	}
	require.Equal(t, []string{"sess_r"}, coll.confirms, "billing's session is confirmed, once")
	require.Equal(t, 1, ful.calls)
	require.NotNil(t, store.rows["chk_r"].ActivatedAt)
}

func TestActivator_InvoicedPassGrantedOnlyOnceBillingSettles(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_p"] = billing.Checkout{
		PromptID: "chk_p", CandidateID: "cand_p", PlanID: "pro", Status: billing.StatusPending,
		Kind: billing.KindInvoice, BillingInvoiceID: "inv_p", BillingSessionRef: "sess_p",
	}
	coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{InvoiceID: "inv_p", InvoiceState: "ISSUED"}}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs).WithInvoices(coll)

	err := act.Activate(context.Background(), "chk_p", billing.StatusPaid, "", "")
	require.ErrorIs(t, err, billing.ErrPaymentNotSettled)
	require.Zero(t, subs.calls, "no pass before billing settles the invoice")
	require.Nil(t, store.rows["chk_p"].ActivatedAt)
	require.Equal(t, 1, store.released, "the claim is released for a retry")

	coll.confirm = billing.ConfirmPaymentResult{InvoiceID: "inv_p", InvoiceState: "PAID", Paid: true}
	require.NoError(t, act.Activate(context.Background(), "chk_p", billing.StatusPaid, "", ""))
	require.Equal(t, 1, subs.calls)
	require.Equal(t, "chk_p", subs.lastSub, "the purchase id keys the grant, as before")
	require.NotNil(t, store.rows["chk_p"].ActivatedAt)
}

func TestActivator_InvoicedPurchaseWithoutBillingIsRetried(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_n"] = billing.Checkout{PromptID: "chk_n", CandidateID: "c", PlanID: "pro", Status: billing.StatusPending,
		Kind: billing.KindInvoice, BillingSessionRef: "sess_n"}
	subs := &fakeActivator{}
	err := billing.NewActivator(store, subs).Activate(context.Background(), "chk_n", billing.StatusPaid, "", "")
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
	require.Zero(t, subs.calls)

	coll := &fakeCollection{confirmErr: errors.New("billing down")}
	err = billing.NewActivator(store, subs).WithInvoices(coll).Activate(context.Background(), "chk_n", billing.StatusPaid, "", "")
	require.Error(t, err)
	require.Zero(t, subs.calls)
}

// The reconciler polls billing's session of an invoiced purchase, not the
// purchase id (which no checkout session carries).
func TestReconciler_PollsBillingSessionOfInvoicedPurchase(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_i"] = billing.Checkout{PromptID: "chk_i", CandidateID: "c", PlanID: string(billing.ProductATSReport),
		Status: billing.StatusPending, Kind: billing.KindInvoice, BillingSessionRef: "sess_i"}
	coll := &fakeCollection{confirm: billing.ConfirmPaymentResult{Paid: true}}
	ful := &countingFulfiller{}
	act := billing.NewActivator(store, &fakeActivator{}).WithOneTimeFulfiller(ful).WithInvoices(coll)
	gw := &fakeGateway{statuses: map[string]billing.StatusResult{"sess_i": {Status: billing.StatusPaid}}}

	res, err := billing.NewReconciler(store, gw, act, 10).Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res.Activated)
	require.Equal(t, billing.StatusPaid, store.rows["chk_i"].Status)
	require.Equal(t, []string{"sess_i"}, coll.confirms)
	require.Equal(t, 1, ful.calls)
}

func TestCheckout_SessionRef(t *testing.T) {
	t.Parallel()
	require.Equal(t, "sess_1", billing.Checkout{PromptID: "chk_1", BillingSessionRef: "sess_1"}.SessionRef())
	require.Equal(t, "chk_1", billing.Checkout{PromptID: "chk_1"}.SessionRef(), "a session the product opened")
	require.Equal(t, "sess_s", billing.Checkout{PromptID: "sess_s", Kind: billing.KindSubscription}.SessionRef())
}

func TestConnectBilling_VoidInvoice(t *testing.T) {
	t.Parallel()
	srv := &billingServer{bySource: map[string]*billingv1.Invoice{}}
	cb := connectBilling(t, srv)

	require.NoError(t, cb.VoidInvoice(context.Background(), "inv_1"))
	require.Equal(t, []string{"inv_1"}, srv.voided)
	require.Error(t, cb.VoidInvoice(context.Background(), " "), "an invoice id is required")
	require.Len(t, srv.voided, 1)
}

// An invoiced local-currency purchase links card in USD on billing's
// checkout page, as the hosted session did: the link carries the purchase
// id the dashboard resolves. USD purchases, job posts and countries not
// offered USD carry none.
func TestPaymentGateway_InvoiceCheckoutCarriesCardAlternative(t *testing.T) {
	t.Parallel()
	post, ok := billing.PostingProductByID("post_14d_x5")
	require.True(t, ok)
	tests := []struct {
		name     string
		plan     billing.Plan
		country  string
		currency string
		want     bool
	}{
		{name: "KES CV report", plan: billing.ATSReportProduct(), country: "KE", want: true},
		{name: "the same report in USD", plan: billing.ATSReportProduct(), country: "KE", currency: "USD"},
		{name: "Nigeria is offered card in USD", plan: billing.ATSReportProduct(), country: "NG", want: true},
		{name: "South Africa pays USD already", plan: billing.ATSReportProduct(), country: "ZA"},
		{name: "job posts use the post page", plan: post.Plan, country: "KE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &fakeInvoices{collect: billing.StartSubscriptionResult{
				PageURL: "https://pay.stawi.org/c/sess_9", SessionRef: "sess_9"}}
			g := billing.NewPaymentGatewayWithCheckout(nil, &fakeCheckout{}, billing.GatewayOptions{
				PublicSiteURL: "https://stawicv.com", Invoices: inv,
			})

			res, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
				CandidateID: "cand_1", Plan: tt.plan, Country: tt.country, Price: priceIn(t, tt.plan, tt.country, tt.currency),
			})

			require.NoError(t, err)
			require.Equal(t, billing.KindInvoice, res.Kind)
			require.Len(t, inv.collects, 1)
			alts := inv.collects[0].Alternatives
			if !tt.want {
				require.Empty(t, alts)
				return
			}
			require.Equal(t, []billing.HostedAlternative{{
				MethodType: "card",
				Label:      "Pay by card in USD (US$7)",
				URL:        "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_ref=" + res.PromptID,
			}}, alts)
		})
	}
}
