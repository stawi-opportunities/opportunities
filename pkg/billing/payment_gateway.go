package billing

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/payment/connectrpc/go/v2/v1/paymentv1connect"
	paymentv1 "buf.build/gen/go/antinvestor/payment/protocolbuffers/go/v1"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// PaymentClient is the subset of the antinvestor PaymentServiceClient the
// gateway uses. Declaring it locally lets tests substitute a fake without the
// full Connect client surface.
type PaymentClient interface {
	CreatePaymentLink(ctx context.Context, req *paymentv1.CreatePaymentLinkRequest) (*paymentv1.CreatePaymentLinkResponse, error)
	Status(ctx context.Context, req *commonv1.StatusRequest) (*commonv1.StatusResponse, error)
}

// Compile-time assertion that the generated client satisfies our subset.
var _ PaymentClient = (paymentv1connect.PaymentServiceClient)(nil)

// CheckoutMethods returns the payment methods a USD checkout offers (the
// hosted checkout page's method keys; the deployment maps each to a
// provider). ui/data/plans.json repeats them as paymentMethods for the copy
// the pages show ("Pay by card"); pkg/billing tests that both agree. A
// local-currency checkout offers mobile money (MethodsFor).
func CheckoutMethods() []string { return []string{"card"} }

// GatewayOptions configures the production payment gateway.
type GatewayOptions struct {
	// PublicSiteURL is the candidate-facing origin (e.g.
	// https://stawicv.com). Builds return_url after pay.
	PublicSiteURL string

	// CheckoutServiceURI is the base URL for checkout's internal session API
	// (e.g. http://service-payment-checkout.finance.svc:80).
	// Required: CreateCheckout opens the pay.stawi.org hosted checkout page and
	// refuses without it.
	CheckoutServiceURI string

	// CheckoutInternalToken must match CHECKOUT_INTERNAL_TOKEN / signing secret
	// on the checkout service (X-Checkout-Internal-Token).
	CheckoutInternalToken string

	// CheckoutPublicBaseURL is optional override when the session response
	// lacks pageUrl (normally checkout returns PublicBaseURL + /c/{ref}).
	CheckoutPublicBaseURL string

	// Partition is the payer's tenancy the sessions are opened in (the
	// Stawi CV product partition): checkout offers that partition's payment
	// methods and the payment is routed, received and receipted there.
	// Empty: the tenancy of the request's claims, if any.
	Partition Partition

	// Invoices raises a billing invoice for each one-time purchase and
	// opens billing's hosted checkout for it (CreateInvoice, then
	// CollectPayment): billing settles the invoice on ConfirmPayment and
	// sends the customer the receipt. nil: sessions are opened on the
	// checkout service directly and no invoice or receipt is issued
	// (billing not configured on this deploy).
	Invoices InvoiceCollector
}

// paymentGateway collects through the hosted checkout page:
// CheckoutService.CreateCheckoutSession → pay.stawi.org/c/{ref}, which picks
// the payment method and provider. Without a checkout service it refuses.
//
// On success the browser returns to PublicSiteURL/dashboard/?billing=success&session=…
// and Activate still reconciles via prompt/session status.
type paymentGateway struct {
	pay      PaymentClient
	checkout CheckoutSessionClient
	opts     GatewayOptions
}

// NewPaymentGateway builds a Gateway. When opts.CheckoutServiceURI is set,
// sessions are created on the hosted checkout page.
func NewPaymentGateway(pay PaymentClient, opts GatewayOptions) Gateway {
	var co CheckoutSessionClient
	if strings.TrimSpace(opts.CheckoutServiceURI) != "" {
		co = NewHTTPCheckoutClient(
			opts.CheckoutServiceURI,
			opts.CheckoutInternalToken,
			opts.CheckoutPublicBaseURL,
		)
	}
	return &paymentGateway{pay: pay, checkout: co, opts: opts}
}

// NewPaymentGatewayWithCheckout injects a custom checkout client (tests).
func NewPaymentGatewayWithCheckout(pay PaymentClient, checkout CheckoutSessionClient, opts GatewayOptions) Gateway {
	return &paymentGateway{pay: pay, checkout: checkout, opts: opts}
}

func (g *paymentGateway) CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if g.checkout != nil {
		return g.createHostedCheckout(ctx, req)
	}
	// There is no direct-prompt fallback: card payments are only collected on
	// the hosted checkout page.
	return CheckoutResult{
		Status: StatusFailed,
		Route:  RouteCheckout,
		Error:  "checkout is not configured: set CHECKOUT_SERVICE_URI so payers open the hosted checkout page",
	}, nil
}

func (g *paymentGateway) createHostedCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	price := req.price()
	sessionID := "chk_" + xid.New().String()

	// JWT sub === profile_id → ProfileService.GetById → contacts[].detail.
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID == "" {
		profileID = strings.TrimSpace(req.CandidateID)
	}
	if g.opts.Invoices != nil {
		return g.createInvoiceCheckout(ctx, req, price, sessionID, profileID)
	}
	tenantID, partitionID := g.payerTenancy(ctx)

	meta := map[string]string{
		"source":       "opportunities",
		"plan_id":      string(req.Plan.ID),
		"candidate_id": req.CandidateID,
		"profile_id":   profileID,
		"prompt_id":    sessionID,
	}
	if IsOneTimeProduct(req.Plan.ID) {
		meta["product"] = "one_time"
		// product_id is the kind of item (cv_report, job_post), not a
		// price: the card checkout charges the session's amount for it.
		// Card is in USD everywhere, so a local session names none and
		// never offers a card it cannot charge.
		if price.Currency == CurrencyUSD {
			_, meta["product_id"] = invoiceSource(req.Plan.ID)
		}
	}
	if req.Email != "" {
		meta["email"] = req.Email
	}
	if req.Country != "" {
		meta["country"] = req.Country
	}

	// Single checkout identity: our minted chk_* is OrderRef, return URL,
	// ledger prompt_id, SPA poll id, and webhook recovery key. GetSession
	// resolves chk_* via order_ref (and session.Ref as secondary).
	returnURL := g.returnURL(req.Plan.ID, sessionID)

	sessionName := lineTitle(req.Plan)
	sessionDesc := req.Plan.Description
	if sessionDesc == "" {
		if IsOneTimeProduct(req.Plan.ID) {
			sessionDesc = "One-time purchase — " + string(req.Plan.ID)
		} else {
			sessionDesc = "Subscription — " + string(req.Plan.ID)
		}
	}

	created, err := g.checkout.CreateSession(ctx, CreateHostedSessionRequest{
		Name:        sessionName,
		Description: sessionDesc,
		Amount:      price.Amount(),
		Currency:    price.Currency,
		OrderRef:    sessionID,
		ReturnURL:   returnURL,
		// GetById(profileID): contacts[].detail = email/phone; properties.au_name.
		ProfileID:    profileID,
		Email:        req.Email,
		Phone:        req.Phone,
		Methods:      price.Methods,
		Metadata:     meta,
		TenantID:     tenantID,
		PartitionID:  partitionID,
		Alternatives: g.cardAlternatives(req, price, sessionID),
	})
	if err != nil {
		return CheckoutResult{}, fmt.Errorf("billing: create checkout session: %w", err)
	}

	pageURL := created.PageURL
	if pageURL == "" && g.opts.CheckoutPublicBaseURL != "" && created.Ref != "" {
		pageURL = strings.TrimRight(g.opts.CheckoutPublicBaseURL, "/") + "/c/" + created.Ref
	}
	if pageURL == "" {
		return CheckoutResult{
			Status:      StatusFailed,
			Route:       RouteCheckout,
			PromptID:    sessionID,
			Error:       "checkout page url missing",
			AmountMinor: price.AmountMinor,
			Currency:    price.Currency,
		}, nil
	}

	// Always return chk_* — never the opaque session.Ref alone — so SPA poll,
	// ledger, return URL, and webhook share one key. USD is the card-only
	// price, so its payment may be started with the payer's own tap.
	return CheckoutResult{
		Status:        StatusRedirect,
		Route:         RouteCheckout,
		PromptID:      sessionID,
		RedirectURL:   pageURL,
		AmountMinor:   price.AmountMinor,
		Currency:      price.Currency,
		SinglePayable: price.Currency == CurrencyUSD,
	}, nil
}

// lineTitle names a purchase on the pay page, the invoice and the receipt. The
// report's own name starts with "CV", which would read "Stawi CV CV ...".
func lineTitle(p Plan) string {
	if p.ID == ProductATSReport {
		return brand.Name + " report"
	}
	return brand.Name + " " + p.Name
}

// returnURL is where the hosted checkout sends the payer back for a
// purchase: it carries the purchase id the page polls.
func (g *paymentGateway) returnURL(id PlanID, purchaseID string) string {
	switch {
	case IsPostingProduct(id):
		// Back to the post-a-job page, which polls the payment and shows
		// the post going up.
		return strings.TrimRight(g.opts.PublicSiteURL, "/") + "/post-job/?payment=" + url.QueryEscape(purchaseID)
	case IsOneTimeProduct(id):
		// Return to CV tab after one-time purchase.
		return strings.TrimRight(g.opts.PublicSiteURL, "/") + "/dashboard/#cv?ats_report=" + url.QueryEscape(purchaseID)
	default:
		return g.successURL(purchaseID)
	}
}

// createInvoiceCheckout invoices the purchase in billing and opens
// billing's hosted checkout for the invoice. The purchase id (chk_*) stays
// the ledger key, return URL and poll id, and is the invoice's source_ref,
// so a retried CreateInvoice returns the same invoice. The result carries
// billing's session ref, which status polls, ConfirmPayment and refund
// checks read.
func (g *paymentGateway) createInvoiceCheckout(
	ctx context.Context, req CheckoutRequest, price Price, purchaseID, profileID string,
) (CheckoutResult, error) {
	sourceType, itemType := invoiceSource(req.Plan.ID)
	data := map[string]string{
		"source":       "opportunities",
		"plan_id":      string(req.Plan.ID),
		"candidate_id": req.CandidateID,
	}
	if req.Country != "" {
		data["country"] = req.Country
	}
	if price.Rate.RateID != "" {
		// What the local amount was worked out from stays on the invoice.
		data["usd_amount"] = FormatPrice(price.USDCents, CurrencyUSD)
		data["fx_rate"] = price.Rate.PerDollar()
		data["fx_rate_id"] = price.Rate.RateID
		data["fx_rate_at"] = price.Rate.At.UTC().Format(time.RFC3339)
	}
	invoice := InvoiceRequest{
		SourceType:  sourceType,
		SourceRef:   purchaseID,
		ProfileID:   profileID,
		Currency:    price.Currency,
		Description: lineTitle(req.Plan),
		ItemType:    itemType,
		ItemRef:     string(req.Plan.ID),
		AmountMinor: price.AmountMinor,
		Data:        data,
	}
	if req.PurchaseKey != "" {
		invoice.SourceRef = "chk_" + req.PurchaseKey
	}
	inv, err := g.opts.Invoices.CreateInvoice(ctx, invoice)
	if err == nil && req.PurchaseKey != "" && (inv.State == InvoiceStateVoided || inv.TotalMinor != price.AmountMinor) {
		// The same purchase was opened before and never offered: its
		// checkout failed, or it was priced at another rate. This is a new
		// attempt, at the amount the payer was shown.
		if inv.State != InvoiceStateVoided {
			if err := g.opts.Invoices.VoidInvoice(ctx, inv.ID); err != nil {
				return CheckoutResult{}, fmt.Errorf("billing: void invoice %s of an earlier price: %w", inv.ID, err)
			}
		}
		invoice.SourceRef = purchaseID
		inv, err = g.opts.Invoices.CreateInvoice(ctx, invoice)
	}
	if err != nil {
		return CheckoutResult{}, err
	}
	purchaseID = invoice.SourceRef
	collected, err := g.opts.Invoices.CollectPayment(ctx, CollectPaymentRequest{
		InvoiceID:     inv.ID,
		ReturnURL:     g.returnURL(req.Plan.ID, purchaseID),
		Methods:       price.Methods,
		PublicBaseURL: g.opts.CheckoutPublicBaseURL,
		Alternatives:  g.cardAlternatives(req, price, purchaseID),
	})
	if err != nil {
		g.voidUnpaidInvoice(ctx, inv.ID)
		return CheckoutResult{}, err
	}
	res := CheckoutResult{
		Route:             RouteCheckout,
		PromptID:          purchaseID,
		Kind:              KindInvoice,
		BillingInvoiceID:  inv.ID,
		BillingSessionRef: collected.SessionRef,
		AmountMinor:       price.AmountMinor,
		Currency:          price.Currency,
		// USD is charged by card only: the product tap may start Dodo's
		// hosted checkout at once, without a payment-options page.
		SinglePayable: price.Currency == CurrencyUSD,
	}
	if collected.SessionRef == "" || collected.PageURL == "" {
		// A priced purchase always has a payment to collect; an invoice
		// billing reports settled already was not raised by this call.
		res.Status = StatusFailed
		res.Error = "billing returned no checkout page for the invoice"
		if !collected.AlreadyComplete {
			g.voidUnpaidInvoice(ctx, inv.ID)
		}
		return res, nil
	}
	res.Status = StatusRedirect
	res.RedirectURL = collected.PageURL
	return res, nil
}

// voidUnpaidInvoice cancels the invoice of a purchase whose checkout could
// not be opened, so it does not stay owed in billing. Best effort: the
// purchase id is never reused, and the payment history hides an unpaid
// purchase invoice no checkout claimed.
func (g *paymentGateway) voidUnpaidInvoice(ctx context.Context, invoiceID string) {
	if invoiceID == "" || ctx.Err() != nil {
		return
	}
	if err := g.opts.Invoices.VoidInvoice(ctx, invoiceID); err != nil {
		util.Log(ctx).WithError(err).WithField("invoice_id", invoiceID).
			Warn("billing: could not void the invoice of a purchase whose checkout failed")
	}
}

// CardAlternativeParam / CardAlternativeRefParam are the query the web
// app reads to start a card-in-USD checkout for one of the payer's pending
// checkouts (checkout's hand-back uses the same names).
const (
	CardAlternativeParam    = "checkout_alternative"
	CardAlternativeRefParam = "checkout_ref"
	// CardAlternativePlanParam names the plan when no checkout ref is known
	// yet (a subscription's billing session); the payer's own pending
	// checkout of that plan is used.
	CardAlternativePlanParam = "checkout_plan"
)

// cardAlternatives offers card in USD on a local-currency session where the
// payer's country may pay that way, as a link back to the dashboard that
// starts the USD checkout (the page shows it when it has no card itself).
// Job posts are left out: their checkout needs the post, so /post-job/ offers
// "Pay by card in US dollars" beside the local price before checkout.
func (g *paymentGateway) cardAlternatives(req CheckoutRequest, price Price, checkoutID string) []HostedAlternative {
	site := strings.TrimRight(strings.TrimSpace(g.opts.PublicSiteURL), "/")
	if site == "" || price.Currency == CurrencyUSD || IsPostingProduct(req.Plan.ID) {
		return nil
	}
	usd := usdPrice(req.Plan)
	q := url.Values{}
	q.Set(CardAlternativeParam, "card")
	q.Set(CardAlternativeRefParam, checkoutID)
	return []HostedAlternative{{
		MethodType: "card",
		Label:      "Pay by card in USD (" + FormatPrice(usd.AmountMinor, usd.Currency) + ")",
		URL:        site + "/dashboard/?" + q.Encode(),
	}}
}

// payerTenancy is the tenancy a session is opened in: the configured
// product partition, else the request claims' tenancy.
func (g *paymentGateway) payerTenancy(ctx context.Context) (string, string) {
	if g.opts.Partition.Validate() == nil {
		return g.opts.Partition.GetTenantID(), g.opts.Partition.GetPartitionID()
	}
	if claims := security.ClaimsFromContext(ctx); claims != nil {
		return strings.TrimSpace(claims.GetTenantID()), strings.TrimSpace(claims.GetPartitionID())
	}
	return "", ""
}

// successURL is the fixed return target after payment on the hosted checkout page.
func (g *paymentGateway) successURL(promptID string) string {
	site := strings.TrimRight(strings.TrimSpace(g.opts.PublicSiteURL), "/")
	if site == "" {
		return ""
	}
	u, err := url.Parse(site + "/dashboard/")
	if err != nil {
		return site + "/dashboard/?billing=success&prompt_id=" + url.QueryEscape(promptID)
	}
	q := u.Query()
	q.Set("billing", "success")
	q.Set("prompt_id", promptID)
	q.Set("session", promptID)
	u.RawQuery = q.Encode()
	return u.String()
}

func (g *paymentGateway) CheckoutStatus(ctx context.Context, promptID string) (StatusResult, error) {
	// Prefer checkout session status when we have a checkout client and the id
	// looks like a session order ref we minted.
	if g.checkout != nil && promptID != "" {
		// Try as session ref first when GetSession works with orderRef mapping —
		// our CreateSession uses OrderRef=chk_*; Get uses session ref from PageURL.
		// Products poll with PromptID we returned (= sessionID / order ref).
		// GetCheckoutSession needs the ref; we store orderRef=promptID but
		// PageURL uses session.Ref. Status via payment Status still works when
		// checkout has set prompt_id on the session.
		if st, err := g.checkout.GetSession(ctx, promptID); err == nil && st.Ref != "" {
			return mapHostedStatus(st), nil
		}
	}
	if g.pay == nil {
		return StatusResult{Status: StatusPending}, nil
	}
	return g.paymentStatus(ctx, promptID)
}

func mapHostedStatus(st HostedSessionStatus) StatusResult {
	switch st.Status {
	case "completed":
		return StatusResult{Status: StatusPaid, SubscriptionID: st.PromptID}
	case "failed", "expired":
		return StatusResult{Status: StatusFailed}
	case "processing":
		return StatusResult{Status: StatusPending}
	default:
		return StatusResult{Status: StatusPending}
	}
}

func (g *paymentGateway) paymentStatus(ctx context.Context, promptID string) (StatusResult, error) {
	// service-payment Status expects entity_type=prompt for collection prompts.
	extras, _ := structpb.NewStruct(map[string]any{"entity_type": "prompt"})
	resp, err := g.pay.Status(ctx, &commonv1.StatusRequest{
		Id:     promptID,
		Extras: extras,
	})
	if err != nil {
		return StatusResult{}, fmt.Errorf("billing: payment status: %w", err)
	}
	msg := resp
	st := mapStatus(msg.GetStatus())
	redirect := payURLFromExtras(msg.GetExtras(), "")
	errMsg := extraString(msg.GetExtras(), "error")
	if redirect != "" && st != StatusFailed && st != StatusPaid {
		st = StatusRedirect
	}
	return StatusResult{
		Status:         st,
		RedirectURL:    redirect,
		SubscriptionID: msg.GetExternalId(),
		Error:          errMsg,
	}, nil
}

func mapStatus(s commonv1.STATUS) Status {
	switch s {
	case commonv1.STATUS_SUCCESSFUL:
		return StatusPaid
	case commonv1.STATUS_FAILED:
		return StatusFailed
	default:
		return StatusPending
	}
}

func payURLFromExtras(extras *structpb.Struct, successURL string) string {
	if extras == nil {
		return ""
	}
	for _, k := range []string{"checkout_url", "auth_redirect_url", "link", "payment_link"} {
		if u := extraString(extras, k); u != "" && !isOurReturnURL(u, successURL) {
			return u
		}
	}
	return ""
}

func extraString(extras *structpb.Struct, key string) string {
	if extras == nil {
		return ""
	}
	f, ok := extras.GetFields()[key]
	if !ok || f == nil {
		return ""
	}
	return f.GetStringValue()
}

func isOurReturnURL(u, success string) bool {
	if success != "" && strings.HasPrefix(u, success) {
		return true
	}
	return strings.Contains(u, "billing=success") ||
		strings.Contains(u, "/dashboard/?billing=") ||
		strings.Contains(u, "/dashboard?billing=")
}
