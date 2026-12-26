package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/outbound"
)

// CheckoutSessionClient creates hosted checkout sessions on pay.stawi.org
// (service-payment apps/checkout). Provider-agnostic: the session page embeds
// card collection and routes to whatever payment method.route is configured.
type CheckoutSessionClient interface {
	CreateSession(ctx context.Context, req CreateHostedSessionRequest) (CreateHostedSessionResult, error)
	GetSession(ctx context.Context, refOrOrderRef string) (HostedSessionStatus, error)
}

// SessionStarter asks the hosted checkout to start a session's payment
// at once (the payer's own tap on Upgrade): checkout decides from the
// payer's profile whether to send the mobile money prompt, open the card
// processor's page, or show its own page. *HTTPCheckoutClient implements
// it.
type SessionStarter interface {
	StartSession(ctx context.Context, ref string) (StartSessionResult, error)
}

// Outcomes of StartSession (checkout's POST /internal/v1/sessions/{ref}/start).
const (
	StartOutcomePush    = "push"    // the mobile money prompt was sent
	StartOutcomeCard    = "card"    // the card processor's page is being opened
	StartOutcomeHosted  = "hosted"  // another provider page is being opened
	StartOutcomeChoose  = "choose"  // several verified contacts: the payer chooses
	StartOutcomePage    = "page"    // the checkout page leads (nothing started)
	StartOutcomeStarted = "started" // an attempt already exists (no-op)
	StartOutcomePaid    = "paid"    // already paid (no-op)
	StartOutcomeGone    = "gone"    // expired or closed (no-op)
)

// ErrStartNotConfigured is StartSession's answer when the client has no
// internal token: nothing is sent and the payer's pay page starts the
// payment instead.
var ErrStartNotConfigured = errors.New("checkout start not configured: CHECKOUT_INTERNAL_TOKEN is not set")

// StartSessionResult is checkout's answer to a start.
type StartSessionResult struct {
	Outcome string
	PageURL string
}

// CreateHostedSessionRequest is the portable session create payload.
type CreateHostedSessionRequest struct {
	Name        string
	Description string
	Amount      string // decimal major units, e.g. "50.00"
	Currency    string
	OrderRef    string
	ReturnURL   string
	ProfileID   string
	DisplayName string
	Email       string
	Phone       string
	// Methods restricts keys on the page; default card-first on checkout service.
	Methods  []string
	Metadata map[string]string
	// TenantID / PartitionID scope the session to the payer's tenancy: the
	// partition's payment methods and the payment route that turns the
	// payment into a receipt.
	TenantID    string
	PartitionID string
	// Alternatives are other ways the product takes this payment, linked
	// from the hosted page when its own methods cannot (card in USD for a
	// KES session).
	Alternatives []HostedAlternative
}

// HostedAlternative is a product page that takes a payment another way
// (checkout's session alternatives: method_type, label, url).
type HostedAlternative struct {
	MethodType string `json:"method_type"`
	Label      string `json:"label"`
	URL        string `json:"url"`
}

// CreateHostedSessionResult is the pay page the SPA should open.
type CreateHostedSessionResult struct {
	Ref     string
	PageURL string
}

// HostedSessionStatus is a subset of checkout session for polling.
type HostedSessionStatus struct {
	Ref      string
	Status   string // pending | processing | completed | failed | expired
	PromptID string
	OrderRef string
}

// checkoutTimeout bounds one call to the internal checkout sessions API.
const checkoutTimeout = 30 * time.Second

// startTimeout bounds the start call. The payer is waiting on the Upgrade
// tap, and the start is best effort (the pay page starts the payment when
// it is slow), so it gets a shorter client of its own.
const startTimeout = 8 * time.Second

// HTTPCheckoutClient talks to checkout's cluster-internal session API.
//
// Uses POST /internal/v1/sessions with X-Checkout-Internal-Token rather than
// Connect RPC, because Connect on checkout enforces service_checkout
// permissions that product SAs may not hold yet. The token must match
// CHECKOUT_INTERNAL_TOKEN (or CHECKOUT_SIGNING_SECRET) on the checkout service.
type HTTPCheckoutClient struct {
	BaseURL       string
	InternalToken string
	PublicBaseURL string // fallback page URL builder
	HTTPClient    *http.Client
	// StartHTTPClient carries the start call (StartSession) with the
	// shorter startTimeout.
	StartHTTPClient *http.Client
}

// NewHTTPCheckoutClient builds a client for the internal sessions API.
func NewHTTPCheckoutClient(baseURL, internalToken, publicBaseURL string) *HTTPCheckoutClient {
	return &HTTPCheckoutClient{
		BaseURL:       strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		InternalToken: strings.TrimSpace(internalToken),
		PublicBaseURL: strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"),
		// Shared-token auth (X-Checkout-Internal-Token), not OAuth, and no
		// transport retry: replaying a create-session POST could open two.
		HTTPClient:      outbound.NewClient(checkoutTimeout),
		StartHTTPClient: outbound.NewClient(startTimeout),
	}
}

func (c *HTTPCheckoutClient) CreateSession(
	ctx context.Context,
	req CreateHostedSessionRequest,
) (CreateHostedSessionResult, error) {
	if c == nil || c.BaseURL == "" {
		return CreateHostedSessionResult{}, fmt.Errorf("checkout client not configured")
	}
	if c.InternalToken == "" {
		return CreateHostedSessionResult{}, fmt.Errorf(
			"checkout internal token not configured (set CHECKOUT_INTERNAL_TOKEN to match checkout)",
		)
	}

	body := map[string]any{
		"name":         req.Name,
		"description":  req.Description,
		"order_ref":    req.OrderRef,
		"return_url":   req.ReturnURL,
		"amount":       req.Amount,
		"currency":     req.Currency,
		"methods":      req.Methods,
		"metadata":     req.Metadata,
		"profile_id":   req.ProfileID,
		"display_name": req.DisplayName,
		"email":        req.Email,
		"phone":        req.Phone,
	}
	if c.PublicBaseURL != "" {
		body["public_base_url"] = c.PublicBaseURL
	}
	if len(req.Alternatives) > 0 {
		body["alternatives"] = req.Alternatives
	}
	if req.TenantID != "" && req.PartitionID != "" {
		body["tenant_id"] = req.TenantID
		body["partition_id"] = req.PartitionID
	}

	var resp struct {
		Ref     string `json:"ref"`
		PageURL string `json:"page_url"`
		PageUrl string `json:"pageUrl"`
		Error   string `json:"error"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/internal/v1/sessions", body, &resp); err != nil {
		return CreateHostedSessionResult{}, err
	}
	if resp.Error != "" {
		return CreateHostedSessionResult{}, fmt.Errorf("checkout: %s", resp.Error)
	}
	ref := resp.Ref
	pageURL := firstNonEmpty(resp.PageURL, resp.PageUrl)
	if pageURL == "" && c.PublicBaseURL != "" && ref != "" {
		pageURL = c.PublicBaseURL + "/c/" + ref
	}
	if ref == "" || pageURL == "" {
		return CreateHostedSessionResult{}, fmt.Errorf("checkout: empty session response")
	}
	return CreateHostedSessionResult{Ref: ref, PageURL: pageURL}, nil
}

// StartSession starts the session's payment on checkout (idempotent per
// session there: it never sends a second prompt for one session). Like
// CreateSession it is never retried by the transport.
func (c *HTTPCheckoutClient) StartSession(ctx context.Context, ref string) (StartSessionResult, error) {
	if c == nil || c.BaseURL == "" {
		return StartSessionResult{}, fmt.Errorf("checkout client not configured")
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return StartSessionResult{}, fmt.Errorf("checkout: empty session ref")
	}
	if c.InternalToken == "" {
		util.Log(ctx).WithField("session_ref", ref).
			Warn("billing/checkout: CHECKOUT_INTERNAL_TOKEN is not set; payment not started on the tap, the pay page starts it")
		return StartSessionResult{}, ErrStartNotConfigured
	}
	var resp struct {
		Ref     string `json:"ref"`
		Outcome string `json:"outcome"`
		PageURL string `json:"page_url"`
		Error   string `json:"error"`
	}
	path := "/internal/v1/sessions/" + url.PathEscape(ref) + "/start"
	client := c.StartHTTPClient
	if client == nil {
		client = outbound.NewClient(startTimeout)
	}
	if err := c.doJSONWith(ctx, client, http.MethodPost, path, map[string]any{}, &resp); err != nil {
		return StartSessionResult{}, err
	}
	if resp.Error != "" {
		return StartSessionResult{}, fmt.Errorf("checkout: %s", resp.Error)
	}
	return StartSessionResult{Outcome: resp.Outcome, PageURL: resp.PageURL}, nil
}

// StartDirectCheckout asks checkout to start a session's payment on the
// payer's own tap when the result may start at once (StartsDirect). It
// resolves the session ref from BillingSessionRef, else from RedirectURL
// under publicBaseURL. Best effort: failures are logged and the payer's
// hosted page still offers the payment.
func StartDirectCheckout(
	ctx context.Context,
	starter SessionStarter,
	publicBaseURL string,
	res CheckoutResult,
) (StartSessionResult, bool) {
	if starter == nil || !StartsDirect(res) {
		return StartSessionResult{}, false
	}
	ref := strings.TrimSpace(res.BillingSessionRef)
	if ref == "" {
		var ok bool
		ref, ok = HostedSessionRef(res.RedirectURL, publicBaseURL)
		if !ok {
			util.Log(ctx).WithField("redirect_url", res.RedirectURL).
				Warn("billing/checkout: pay page is not a checkout session page; payment not started")
			return StartSessionResult{}, false
		}
	}
	started, err := starter.StartSession(ctx, ref)
	if errors.Is(err, ErrStartNotConfigured) {
		return StartSessionResult{}, false // StartSession logged it once
	}
	if err != nil {
		util.Log(ctx).WithError(err).WithField("session_ref", ref).
			Warn("billing/checkout: could not start the payment; the pay page starts it")
		return StartSessionResult{}, false
	}
	util.Log(ctx).WithField("session_ref", ref).WithField("outcome", started.Outcome).
		Info("billing/checkout: payment started on the hosted checkout")
	return started, true
}

// HostedSessionRef is the checkout session ref of a hosted checkout page
// URL (https://<checkout host>[/prefix]/c/{ref}): the ref is the single path
// segment after /c/. When publicBaseURL is set, the page must be on its host
// and under its path prefix (e.g. https://stawicv.com/pay/c/{ref}). Anything
// else is refused.
func HostedSessionRef(pageURL, publicBaseURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", false
	}
	prefix := ""
	if base := strings.TrimSpace(publicBaseURL); base != "" {
		b, err := url.Parse(base)
		if err != nil || b.Host == "" || !strings.EqualFold(b.Host, u.Host) {
			return "", false
		}
		prefix = strings.TrimRight(b.Path, "/")
		if prefix == "/" {
			prefix = ""
		}
	}
	path := strings.TrimSuffix(u.Path, "/")
	if prefix != "" {
		rest, ok := strings.CutPrefix(path, prefix)
		if !ok {
			return "", false
		}
		path = rest
	}
	rest, ok := strings.CutPrefix(path, "/c/")
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	return rest, true
}

// GetSession loads session status by session ref or product order_ref (chk_*).
// This is how matching detects completed payments and activates subscriptions.
func (c *HTTPCheckoutClient) GetSession(ctx context.Context, refOrOrderRef string) (HostedSessionStatus, error) {
	if c == nil || c.BaseURL == "" {
		return HostedSessionStatus{}, fmt.Errorf("checkout client not configured")
	}
	id := strings.TrimSpace(refOrOrderRef)
	if id == "" {
		return HostedSessionStatus{}, fmt.Errorf("checkout: empty session id")
	}

	var resp struct {
		Ref      string `json:"ref"`
		Status   string `json:"status"`
		PromptID string `json:"prompt_id"`
		OrderRef string `json:"order_ref"`
		Error    string `json:"error"`
	}

	// Prefer order_ref lookup when the id looks like our minted chk_* key.
	if strings.HasPrefix(id, "chk_") {
		path := "/internal/v1/sessions?order_ref=" + url.QueryEscape(id)
		if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err == nil && resp.Ref != "" {
			return HostedSessionStatus{
				Ref: resp.Ref, Status: resp.Status, PromptID: resp.PromptID, OrderRef: resp.OrderRef,
			}, nil
		}
	}

	// Session ref path (and fallback if order_ref route is older).
	path := "/internal/v1/sessions/" + url.PathEscape(id)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		// Last resort: public status endpoint (works when id is the session ref).
		if st, pubErr := c.publicStatus(ctx, id); pubErr == nil {
			return st, nil
		}
		return HostedSessionStatus{}, err
	}
	if resp.Error != "" {
		return HostedSessionStatus{}, fmt.Errorf("checkout: %s", resp.Error)
	}
	if resp.Ref == "" {
		resp.Ref = id
	}
	return HostedSessionStatus{
		Ref: resp.Ref, Status: resp.Status, PromptID: resp.PromptID, OrderRef: resp.OrderRef,
	}, nil
}

func (c *HTTPCheckoutClient) publicStatus(ctx context.Context, ref string) (HostedSessionStatus, error) {
	path := "/c/" + url.PathEscape(ref) + "/status"
	var resp struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return HostedSessionStatus{}, err
	}
	if resp.Error == "not_found" || resp.Status == "" {
		return HostedSessionStatus{}, fmt.Errorf("checkout: session not found")
	}
	return HostedSessionStatus{Ref: ref, Status: resp.Status}, nil
}

func (c *HTTPCheckoutClient) doJSON(ctx context.Context, method, path string, body any, out any) error {
	client := c.HTTPClient
	if client == nil {
		client = outbound.NewClient(checkoutTimeout)
	}
	return c.doJSONWith(ctx, client, method, path, body, out)
}

func (c *HTTPCheckoutClient) doJSONWith(
	ctx context.Context,
	client *http.Client,
	method, path string,
	body any,
	out any,
) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("checkout marshal: %w", err)
		}
		rdr = bytes.NewReader(raw)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	httpReq.Header.Set("Accept", "application/json")
	if c.InternalToken != "" {
		httpReq.Header.Set("X-Checkout-Internal-Token", c.InternalToken)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("checkout request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("checkout http %d: %s", resp.StatusCode, truncate(string(respBody), 256))
	}
	if out == nil || len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("checkout decode: %w", err)
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
