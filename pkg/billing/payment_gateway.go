package billing

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/payment/connectrpc/go/v2/v1/paymentv1connect"
	"github.com/pitabwire/frame/v3/security"
	"github.com/rs/xid"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
)

// PaymentClient is the subset of the antinvestor PaymentServiceClient the
// gateway uses: prompt status, the fallback when a checkout session cannot be
// read. Declaring it locally lets tests substitute a fake.
type PaymentClient interface {
	Status(ctx context.Context, req *commonv1.StatusRequest) (*commonv1.StatusResponse, error)
}

// Compile-time assertion that the generated client satisfies our subset.
var _ PaymentClient = (paymentv1connect.PaymentServiceClient)(nil)

// GatewayOptions configures the production payment gateway.
type GatewayOptions struct {
	// PublicSiteURL is the candidate-facing origin (e.g. https://stawicv.com).
	// Builds return_url after pay.
	PublicSiteURL string

	// CheckoutServiceURI is the base URL for checkout's internal session API
	// (e.g. http://service-payment-checkout.prod-payments.svc). CreateCheckout
	// opens the hosted checkout page (pay.stawi.org/c/{ref}); without it no
	// checkout can be started.
	CheckoutServiceURI string

	// CheckoutInternalToken must match CHECKOUT_INTERNAL_TOKEN / signing secret
	// on the checkout service (X-Checkout-Internal-Token).
	CheckoutInternalToken string

	// CheckoutPublicBaseURL is optional override when the session response
	// lacks pageUrl (normally checkout returns PublicBaseURL + /c/{ref}).
	CheckoutPublicBaseURL string
}

// paymentGateway collects through the hosted checkout of service-payment
// (pay.stawi.org/c/{ref}): the page offers the methods the deployment routes
// (Fincra: card, mobile money, bank transfer by currency) and hands the payer
// to the provider. On success the browser returns to
// PublicSiteURL/dashboard/?billing=success&session=… and Activate reconciles
// via the session status.
type paymentGateway struct {
	pay      PaymentClient
	checkout CheckoutSessionClient
	opts     GatewayOptions
}

// NewPaymentGateway builds a Gateway. Sessions are created on the hosted
// checkout page when opts.CheckoutServiceURI is set.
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
	if g.checkout == nil {
		return CheckoutResult{
			Status: StatusFailed,
			Route:  RouteFlutterwave,
			Error:  "checkout is not configured: set CHECKOUT_SERVICE_URI so payers open the hosted checkout page",
		}, nil
	}
	return g.createHostedCheckout(ctx, req)
}

func (g *paymentGateway) createHostedCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	sessionID := "chk_" + xid.New().String()
	charge := ChargeIn(req.Plan, req.Country, req.Currency)

	// USD is card only. A local currency offers every method the deployment
	// routes for it (mobile money, bank transfer, card where Fincra takes it).
	var methods []string
	if charge.Currency == CurrencyUSD {
		methods = []string{"card"}
	}

	// JWT sub === profile_id → ProfileService.GetById → contacts[].detail.
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID == "" {
		profileID = strings.TrimSpace(req.CandidateID)
	}

	meta := map[string]string{
		"source":       "opportunities",
		"plan_id":      string(req.Plan.ID),
		"candidate_id": req.CandidateID,
		"profile_id":   profileID,
		"prompt_id":    sessionID,
		"usd_cents":    strconv.Itoa(req.Plan.USDCents),
	}
	if IsOneTimeProduct(req.Plan.ID) {
		meta["product"] = "one_time"
		meta["product_id"] = string(req.Plan.ID)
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
	returnURL := g.successURL(sessionID)
	if IsOneTimeProduct(req.Plan.ID) {
		// Return to CV tab after one-time purchase.
		returnURL = strings.TrimRight(g.opts.PublicSiteURL, "/") + "/dashboard/#cv?ats_report=" + url.QueryEscape(sessionID)
	}

	sessionName := brand.Name + " " + req.Plan.Name
	sessionDesc := req.Plan.Description
	if sessionDesc == "" {
		if IsOneTimeProduct(req.Plan.ID) {
			sessionDesc = "One-time purchase — " + string(req.Plan.ID)
		} else {
			sessionDesc = "Subscription — " + string(req.Plan.ID)
		}
	}

	// The payer's tenancy (from the verified JWT) scopes the session.
	var tenantID, partitionID string
	if claims := security.ClaimsFromContext(ctx); claims != nil {
		tenantID, partitionID = claims.GetTenantID(), claims.GetPartitionID()
	}

	created, err := g.checkout.CreateSession(ctx, CreateHostedSessionRequest{
		TenantID:    tenantID,
		PartitionID: partitionID,
		Name:        sessionName,
		Description: sessionDesc,
		Amount:      charge.Amount,
		Currency:    charge.Currency,
		OrderRef:    sessionID,
		ReturnURL:   returnURL,
		// GetById(profileID): contacts[].detail = email/phone; properties.au_name.
		ProfileID: profileID,
		Email:     req.Email,
		Phone:     req.Phone,
		Methods:   methods,
		Metadata:  meta,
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
			Status:   StatusFailed,
			Route:    RouteFlutterwave,
			PromptID: sessionID,
			Error:    "checkout page url missing",
		}, nil
	}

	// Always return chk_* — never the opaque session.Ref alone — so SPA poll,
	// ledger, return URL, and webhook share one key.
	return CheckoutResult{
		Status:      StatusRedirect,
		Route:       RouteFlutterwave,
		PromptID:    sessionID,
		RedirectURL: pageURL,
		Amount:      charge.Amount,
		Currency:    charge.Currency,
	}, nil
}

// successURL is the fixed return target after payment (hosted checkout or FW).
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

func formatPlanAmount(plan Plan) string {
	// USDCents → major units with 2 decimal places.
	major := plan.USDCents / 100
	minor := plan.USDCents % 100
	return strconv.FormatInt(int64(major), 10) + "." + fmt.Sprintf("%02d", minor)
}
