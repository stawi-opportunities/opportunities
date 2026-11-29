package v1_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// --- GET /billing/plans ------------------------------------------------

func TestPlansHandler_ReturnsCatalogAndRoute(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
	req.Header.Set("CF-IPCountry", "KE")
	rec := httptest.NewRecorder()
	v1.PlansHandler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Country string `json:"country"`
		Route   string `json:"route"`
		Plans   []struct {
			ID       string `json:"id"`
			USDCents int    `json:"usd_cents"`
			Price    struct {
				Amount   string `json:"amount"`
				Currency string `json:"currency"`
			} `json:"price"`
			Prices []struct {
				Amount   string `json:"amount"`
				Currency string `json:"currency"`
				CardOnly bool   `json:"card_only"`
			} `json:"prices"`
		} `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "KE", body.Country)
	require.Equal(t, "CHECKOUT", body.Route, "provider-neutral route label")
	require.Len(t, body.Plans, 1, "only Starter is sold")
	starter := body.Plans[0]
	require.Equal(t, "starter", starter.ID)
	require.Equal(t, 1000, starter.USDCents, "the USD catalog price stays for older clients")
	require.Equal(t, "1300.00", starter.Price.Amount, "Kenya is priced in KES")
	require.Equal(t, "KES", starter.Price.Currency)
	require.Len(t, starter.Prices, 2)
	require.Equal(t, "USD", starter.Prices[1].Currency, "USD card beside the local price")
	require.True(t, starter.Prices[1].CardOnly)
}

func TestPlansHandler_USDOutsideLocalPriceCountries(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
	req.Header.Set("CF-IPCountry", "FR")
	rec := httptest.NewRecorder()
	v1.PlansHandler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"price":{"amount":"10.00","currency":"USD","card_only":true}`)
}

// --- POST /billing/checkout --------------------------------------------

type stubGateway struct {
	createResult billing.CheckoutResult
	createErr    error
	statusResult billing.StatusResult
	statusErr    error
	lastReq      billing.CheckoutRequest
}

func (g *stubGateway) CreateCheckout(_ context.Context, req billing.CheckoutRequest) (billing.CheckoutResult, error) {
	g.lastReq = req
	return g.createResult, g.createErr
}

func (g *stubGateway) CheckoutStatus(_ context.Context, _ string) (billing.StatusResult, error) {
	return g.statusResult, g.statusErr
}

func candReq(t *testing.T, method, target, candidateID, body string) *http.Request {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	r.Header.Set("X-Candidate-ID", candidateID)
	return r
}

func TestCheckoutHandler_NilStoreFailsClosed(t *testing.T) {
	t.Parallel()
	gw := &stubGateway{createResult: billing.CheckoutResult{
		Status: billing.StatusRedirect, Route: billing.RouteFlutterwave,
		PromptID: "chk_1", RedirectURL: "https://pay/abc",
	}}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"starter"}`))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), "checkout_store_unavailable")
	require.Equal(t, "cand_1", gw.lastReq.CandidateID)
}

func TestCheckoutAndChangePlan_RefuseWithdrawnPlans(t *testing.T) {
	t.Parallel()
	for _, plan := range []string{"managed", "Managed", "pro"} {
		gw := &stubGateway{}
		h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"`+plan+`"}`))
		require.Equal(t, http.StatusBadRequest, rec.Code, plan)
		require.Contains(t, rec.Body.String(), "plan_not_available")
		require.Contains(t, rec.Body.String(), "choose Starter")
		require.Empty(t, gw.lastReq.CandidateID, "no checkout is started for %s", plan)

		repo := repository.NewCandidateRepository(func(context.Context, bool) *gorm.DB { return nil })
		ch := httpmw.NewCandidateAuth(nil)(v1.ChangePlanHandler(v1.BillingLifecycleDeps{Candidates: repo}))
		rec = httptest.NewRecorder()
		ch.ServeHTTP(rec, candReq(t, http.MethodPost, "/billing/change-plan", "cand_1", `{"plan_id":"`+plan+`"}`))
		require.Equal(t, http.StatusBadRequest, rec.Code, plan)
		require.Contains(t, rec.Body.String(), "plan_not_available")
	}
}

func TestCheckoutHandler_RejectsUnknownPlan(t *testing.T) {
	t.Parallel()
	gw := &stubGateway{}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"free"}`))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "invalid_plan")
}

func TestCheckoutHandler_GatewayUnavailableIs503(t *testing.T) {
	t.Parallel()
	gw := &stubGateway{createErr: billing.ErrGatewayUnavailable}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"starter"}`))

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), "billing_unavailable")
}

// --- GET /billing/checkout/status --------------------------------------

func TestCheckoutStatusHandler_RequiresPromptID(t *testing.T) {
	t.Parallel()
	gw := &stubGateway{}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutStatusHandler(v1.CheckoutStatusDeps{Gateway: gw}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, candReq(t, http.MethodGet, "/billing/checkout/status", "cand_1", ""))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "missing_prompt_id")
}

func TestCheckoutStatusHandler_NoStoreIs503(t *testing.T) {
	t.Parallel()
	// Without a Store the handler cannot enforce ownership, so it must refuse
	// rather than poll the gateway by a guessable prompt_id — otherwise any
	// candidate could read another's checkout (IDOR).
	gw := &stubGateway{statusResult: billing.StatusResult{Status: billing.StatusPaid, SubscriptionID: "sub-1"}}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutStatusHandler(v1.CheckoutStatusDeps{Gateway: gw}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, candReq(t, http.MethodGet, "/billing/checkout/status?prompt_id=chk_1", "cand_1", ""))

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), "status_unavailable")
}

// --- POST /billing/webhook ---------------------------------------------

func TestWebhookHandler_RejectsBadSignature(t *testing.T) {
	t.Parallel()
	h := v1.WebhookHandler(v1.WebhookDeps{Secret: "topsecret"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/billing/webhook", strings.NewReader(`{"prompt_id":"x","status":"SUCCESSFUL"}`))
	req.Header.Set("X-Payment-Signature", "sha256=deadbeef")
	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "invalid_signature")
}

func TestWebhookHandler_NoSecretRefuses(t *testing.T) {
	t.Parallel()
	// A webhook with no configured secret cannot authenticate the caller and
	// must fail closed — it activates paid subscriptions, so it must never
	// process an unsigned request.
	h := v1.WebhookHandler(v1.WebhookDeps{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/billing/webhook", strings.NewReader(`{"prompt_id":"x","status":"SUCCESSFUL"}`))
	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "webhook_not_configured")
}

func TestWebhookHandler_ValidSignatureAccepts(t *testing.T) {
	t.Parallel()
	const secret = "topsecret"
	body := `{"prompt_id":"x","status":"SUCCESSFUL"}`
	now := time.Unix(1_800_000_000, 0)
	h := v1.WebhookHandler(v1.WebhookDeps{Secret: secret, Now: func() time.Time { return now }})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signedWebhook(secret, body, now))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"ok":true`)
}

// The timestamp is signed and must be within the replay window, so a
// captured request cannot be replayed later or re-signed with a new time.
func TestWebhookHandler_ReplayWindow(t *testing.T) {
	t.Parallel()
	const secret = "topsecret"
	body := `{"prompt_id":"x","status":"SUCCESSFUL"}`
	now := time.Unix(1_800_000_000, 0)
	h := v1.WebhookHandler(v1.WebhookDeps{Secret: secret, Now: func() time.Time { return now }})
	for _, tc := range []struct {
		name string
		req  func() *http.Request
		want int
	}{
		{"at window edge", func() *http.Request {
			return signedWebhook(secret, body, now.Add(-v1.WebhookReplayWindow))
		}, http.StatusOK},
		{"slightly in the future", func() *http.Request {
			return signedWebhook(secret, body, now.Add(time.Minute))
		}, http.StatusOK},
		{"older than window", func() *http.Request {
			return signedWebhook(secret, body, now.Add(-v1.WebhookReplayWindow-time.Second))
		}, http.StatusUnauthorized},
		{"too far in the future", func() *http.Request {
			return signedWebhook(secret, body, now.Add(v1.WebhookReplayWindow+time.Second))
		}, http.StatusUnauthorized},
		{"missing timestamp", func() *http.Request {
			r := signedWebhook(secret, body, now)
			r.Header.Del("X-Payment-Timestamp")
			return r
		}, http.StatusUnauthorized},
		{"non-numeric timestamp", func() *http.Request {
			r := signedWebhook(secret, body, now)
			r.Header.Set("X-Payment-Timestamp", "yesterday")
			return r
		}, http.StatusUnauthorized},
		{"fresh timestamp swapped onto an old signature", func() *http.Request {
			r := signedWebhook(secret, body, now.Add(-time.Hour))
			r.Header.Set("X-Payment-Timestamp", strconv.FormatInt(now.Unix(), 10))
			return r
		}, http.StatusUnauthorized},
		{"body-only signature (old scheme)", func() *http.Request {
			r := signedWebhook(secret, body, now)
			r.Header.Set("X-Payment-Signature", "sha256="+webhookSig(secret, body))
			return r
		}, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, tc.req())
			require.Equal(t, tc.want, rec.Code, rec.Body.String())
		})
	}
}

func TestWebhookHandler_MissingPromptIDIs400(t *testing.T) {
	t.Parallel()
	const secret = "topsecret"
	body := `{"status":"SUCCESSFUL"}`
	h := v1.WebhookHandler(v1.WebhookDeps{Secret: secret})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signedWebhook(secret, body, time.Now()))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "missing_prompt_id")
}

// signedWebhook builds a webhook request signed the way the handler
// verifies: HMAC over "<unix ts>.<body>", timestamp in its own header.
func signedWebhook(secret, body string, at time.Time) *http.Request {
	ts := strconv.FormatInt(at.Unix(), 10)
	r := httptest.NewRequest(http.MethodPost, "/billing/webhook", strings.NewReader(body))
	r.Header.Set("X-Payment-Timestamp", ts)
	r.Header.Set("X-Payment-Signature", "sha256="+webhookSig(secret, ts+"."+body))
	return r
}

// webhookSig computes the HMAC-SHA256 hex digest of msg.
func webhookSig(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}
