package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/billing/connectrpc/go/v2/collection/v1/collectionv1connect"
	"buf.build/gen/go/antinvestor/billing/connectrpc/go/v2/v1/billingv1connect"
	collectionv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/collection/v1"
	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// billingWire stands in for service-billing and the hosted checkout over
// HTTP, with the rules a purchase has to meet there: an invoice has one
// positive line, and its session opens only when every method asked for can
// charge it: card needs the item's product (job_post in USD), mobile money
// the currency. POST /test/pay/{ref} is the payer paying.
type billingWire struct {
	mu       sync.Mutex
	invoices map[string]*billingv1.CreateInvoiceRequest
	opened   map[string]string // session ref -> method
	paid     map[string]bool
}

// wireInvoices and wireCollection are billingWire's two services.
type wireInvoices struct {
	billingv1connect.UnimplementedBillingServiceHandler
	*billingWire
}

type wireCollection struct {
	collectionv1connect.UnimplementedCollectionServiceHandler
	*billingWire
}

func (b wireInvoices) CreateInvoice(_ context.Context, req *billingv1.CreateInvoiceRequest) (*billingv1.CreateInvoiceResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(req.GetLines()) != 1 || req.GetLines()[0].GetUnitPrice().GetUnits() <= 0 || !req.GetIssue() {
		return nil, connect.NewError(connect.CodeInvalidArgument, "one issued line with a price")
	}
	id := "inv_" + util.IDString()
	b.invoices[id] = req
	return &billingv1.CreateInvoiceResponse{Data: &billingv1.Invoice{Id: id, Currency: req.GetCurrency()}}, nil
}

func (b wireCollection) CollectPayment(_ context.Context, req *collectionv1.CollectPaymentRequest) (*collectionv1.CollectPaymentResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	inv := b.invoices[req.GetInvoiceId()]
	if inv == nil || len(req.GetMethods()) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "an invoice and its methods")
	}
	for _, m := range req.GetMethods() {
		card := m == "card" && inv.GetCurrency() == "USD" && inv.GetLines()[0].GetItemType() == "job_post"
		momo := m == "mobile_money" && slices.Contains([]string{"KES", "NGN"}, inv.GetCurrency())
		if !card && !momo {
			return nil, connect.NewError(connect.CodeUnavailable, m+" cannot charge this invoice")
		}
	}
	ref := "sess_" + util.IDString()
	b.opened[ref] = req.GetMethods()[0]
	return &collectionv1.CollectPaymentResponse{Data: &collectionv1.CollectionResult{
		SessionRef: ref, PageUrl: "https://pay.stawi.test/c/" + ref, InvoiceId: req.GetInvoiceId()}}, nil
}

func (b wireCollection) ConfirmPayment(_ context.Context, req *collectionv1.ConfirmPaymentRequest) (*collectionv1.ConfirmPaymentResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return &collectionv1.ConfirmPaymentResponse{Paid: b.paid[req.GetSessionRef()], InvoiceState: "PAID"}, nil
}

// serve is the wire's base URL: this fake, or the real services of
// service-payment when ATS_TEST_BILLING_URL names them (same paths).
func (b *billingWire) serve(t *testing.T) string {
	if u := os.Getenv("ATS_TEST_BILLING_URL"); u != "" {
		return u
	}
	mux := http.NewServeMux()
	server := connect.NewServer()
	billingv1connect.RegisterBillingServiceHandler(server, wireInvoices{billingWire: b})
	collectionv1connect.RegisterCollectionServiceHandler(server, wireCollection{billingWire: b})
	connecthttp.Mount(mux, server)
	mux.HandleFunc("GET /internal/v1/sessions/{ref}", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		status := "pending"
		if b.paid[r.PathValue("ref")] {
			status = "completed"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"ref": r.PathValue("ref"), "status": status})
	})
	mux.HandleFunc("POST /test/pay/{ref}", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.opened[r.PathValue("ref")] != r.URL.Query().Get("method") {
			http.Error(w, "method not offered", http.StatusConflict)
			return
		}
		b.paid[r.PathValue("ref")] = true
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

type servedMobileMoney []billing.MobileMoneyLocality

func (m servedMobileMoney) Localities(context.Context) []billing.MobileMoneyLocality { return m }

// Every poster can buy job posts through service-billing and the hosted
// checkout: by mobile money in their currency where it can charge their
// phone, else by card in USD, never a page with no way to pay. One payment
// covers the whole cart and grants its posts once.
type postStartRecorder struct {
	mu   sync.Mutex
	refs []string
}

func (s *postStartRecorder) StartSession(_ context.Context, ref string) (billing.StartSessionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs = append(s.refs, ref)
	return billing.StartSessionResult{Outcome: billing.StartOutcomeCard}, nil
}

func (s *postStartRecorder) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.refs)
}

func (s *postStartRecorder) since(n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.refs[n:]...)
}

func (s *PostSuite) TestPaidPost_ThroughBillingForEveryBuyer() {
	t := s.T()
	wire := &billingWire{invoices: map[string]*billingv1.CreateInvoiceRequest{}, opened: map[string]string{}, paid: map[string]bool{}}
	url := wire.serve(t)
	client := connect.NewClient(connecthttp.NewTransport(http.DefaultClient, url))
	cb, err := billing.NewConnectBilling(collectionv1connect.NewCollectionServiceClient(client),
		billingv1connect.NewBillingServiceClient(client), billing.Partition{TenantID: "stawicv-tenant", PartitionID: "stawicv-partition"})
	require.NoError(t, err)
	starter := &postStartRecorder{}
	_, deps, srv := s.startWith(t, ServiceOptions{
		PostCheckout: billing.NewPaymentGateway(nil, billing.GatewayOptions{
			PublicSiteURL: "https://stawicv.test", CheckoutServiceURI: url, CheckoutInternalToken: "test-token", Invoices: cb}),
		PostBilling: cb,
		PostStarter: starter,
		MobileMoney: servedMobileMoney{
			{Country: "KE", Prefix: "254", Currencies: []string{"KES"}},
			{Country: "NG", Prefix: "234", Currencies: []string{"NGN"}},
		},
	})

	ngPhone := fmt.Sprintf("+234803%07d", time.Now().UnixNano()%10_000_000)
	for name, tc := range map[string]struct {
		country, phone, ask string
		currency, method    string
		minor               int64
	}{
		"Kenyan phone: KES":               {"KE", newPhone(), "", "KES", "mobile_money", 507900},
		"Kenyan by email only: USD card":  {"KE", "", "", "USD", "card", 3900},
		"Kenyan phone asking for card":    {"KE", newPhone(), "USD", "USD", "card", 3900},
		"Nigerian phone: NGN":             {"NG", ngPhone, "", "NGN", "mobile_money", 5433100},
		"Nigerian by email only: USD":     {"NG", "", "", "USD", "card", 3900},
		"Foreign phone in Kenya: USD":     {"KE", "+256772123456", "", "USD", "card", 3900},
		"Country without a local price":   {"FR", "", "", "USD", "card", 3900},
		"Ghana, mobile money not serving": {"GH", "+233241234567", "", "USD", "card", 3900},
	} {
		s.Run(name, func() {
			t := s.T()
			ctx := t.Context()
			poster := "poster-" + util.IDString()
			deps.Emails.Verify(poster, poster+"@verified.test")
			if tc.phone != "" {
				deps.Emails.VerifyPhone(poster, tc.phone)
			}
			me := srv.asIn(poster, tc.country)
			before := starter.count()
			bought, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_30d_x3", Currency: tc.ask})
			require.NoError(t, err)
			pay := bought.GetPayment()
			require.Equal(t, tc.currency, pay.GetCurrency())
			require.Equal(t, tc.minor, pay.GetAmountMinor(), "3 jobs × 1 month, paid once")
			ref := pay.GetRedirectUrl()[strings.LastIndex(pay.GetRedirectUrl(), "/")+1:]
			require.NotEmpty(t, ref)
			if tc.currency == "USD" {
				require.Equal(t, []string{ref}, starter.since(before), "a card-only posting checkout starts directly")
			} else {
				require.Empty(t, starter.since(before), "a mobile money checkout stays on its page")
			}

			state := func() string {
				st, err := me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: pay.GetPaymentId()})
				require.NoError(t, err)
				return st.GetStatus()
			}
			require.Equal(t, "pending", state())
			require.NoError(t, payOn(ctx, url, ref, tc.method, tc.country))
			require.Equal(t, "paid", state())
			require.Equal(t, "paid", state(), "polling again grants nothing more")
			cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
			require.NoError(t, err)
			require.Equal(t, []*atsv1.PostCredits{{Days: 30, Count: 3}}, protoCredits(cfg))
		})
	}
}

// payOn pays the session as its payer would, on method.
func payOn(ctx context.Context, base, ref, method, country string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/test/pay/"+ref+"?method="+method+"&country="+country, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errors.New("pay: " + resp.Status)
	}
	return nil
}
