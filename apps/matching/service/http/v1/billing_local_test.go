package v1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

type planPrice struct {
	AmountMinor int64    `json:"amount_minor"`
	Currency    string   `json:"currency"`
	Display     string   `json:"display"`
	Methods     []string `json:"methods"`
}

type pricedPlan struct {
	ID       string      `json:"id"`
	USDCents int         `json:"usd_cents"`
	Price    planPrice   `json:"price"`
	Prices   []planPrice `json:"prices"`
}

// /billing/plans prices every plan and the CV report for the caller's edge
// country, the default first; the USD fields stay for older clients.
func TestPlansHandler_PricesForTheCallersCountry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		country, wantCurrency, wantStarter, wantATS string
		wantOptions                                 int
	}{
		{"KE", "KES", "KES 1,300", "KES 260", 2},
		{"UG", "UGX", "UGX 37,000", "UGX 7,500", 2},
		{"NG", "NGN", "NGN 15,000", "NGN 3,000", 1},
		{"FR", "USD", "US$10", "US$2", 1},
		{"", "USD", "US$10", "US$2", 1},
	}
	for _, tc := range cases {
		t.Run(tc.country, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
			req.Header.Set("CF-IPCountry", tc.country)
			rec := httptest.NewRecorder()
			v1.PlansHandler().ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			var body struct {
				Country   string       `json:"country"`
				Currency  string       `json:"currency"`
				Plans     []pricedPlan `json:"plans"`
				ATSReport pricedPlan   `json:"ats_report"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, tc.wantCurrency, body.Currency)
			require.Equal(t, "starter", body.Plans[0].ID)
			require.Equal(t, 1000, body.Plans[0].USDCents)
			require.Equal(t, tc.wantStarter, body.Plans[0].Price.Display)
			require.Len(t, body.Plans[0].Prices, tc.wantOptions)
			require.Equal(t, body.Plans[0].Price, body.Plans[0].Prices[0])
			if tc.wantOptions == 2 {
				require.Equal(t, planPrice{AmountMinor: 1000, Currency: "USD", Display: "US$10", Methods: []string{"card"}},
					body.Plans[0].Prices[1])
			}
			require.Equal(t, "ats_report", body.ATSReport.ID)
			require.Equal(t, tc.wantATS, body.ATSReport.Price.Display)
			require.Equal(t, "USD", body.Plans[1].Price.Currency, "Managed is USD only")
		})
	}
}

// A currency the caller's country is not offered is refused before the
// gateway is asked; the chosen currency reaches the gateway, and the
// response names what is charged.
func TestCheckoutHandler_Currency(t *testing.T) {
	t.Parallel()
	gw := &stubGateway{}
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw}))
	req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"starter","currency":"USD"}`)
	req.Header.Set("CF-IPCountry", "ZA")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "currency_not_offered")
	require.Empty(t, gw.lastReq.CandidateID, "the gateway is not called")

	gw = &stubGateway{createResult: billing.CheckoutResult{Status: billing.StatusFailed, Route: billing.RouteCheckout,
		Error: "declined", AmountMinor: 1000, Currency: "USD"}}
	h = httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw}))
	req = candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"starter","currency":"usd"}`)
	req.Header.Set("CF-IPCountry", "KE")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "KE", gw.lastReq.Country)
	require.Equal(t, "USD", gw.lastReq.Currency)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Equal(t, "USD", out["currency"])
	require.InDelta(t, 1000, out["amount_minor"], 0)
	require.InDelta(t, 10, out["amount"], 0)
}

type candidateByID map[string]*domain.CandidateProfile

func (c candidateByID) GetByID(_ context.Context, id string) (*domain.CandidateProfile, error) {
	return c[id], nil
}

func TestReceiptMailer_Content(t *testing.T) {
	t.Parallel()
	end := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	cands := candidateByID{"cand_1": {ProfileID: "prof_1", CurrentPeriodEnd: &end}}
	var sent []notify.Message
	m := &v1.ReceiptMailer{Candidates: cands, Template: "tpl", PublicSiteURL: "https://stawicv.test/",
		Send: func(_ context.Context, msg notify.Message) error {
			sent = append(sent, msg)
			return nil
		}}
	paid := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

	require.NoError(t, m.SendReceipt(context.Background(), billing.PaymentReceipt{PromptID: "sess_1", CandidateID: "cand_1",
		PlanID: "starter", AmountMinor: 130000, Currency: "KES", PaidAt: paid, Subscription: true}))
	require.NoError(t, m.SendReceipt(context.Background(), billing.PaymentReceipt{PromptID: "chk_2", CandidateID: "cand_1",
		PlanID: "ats_report", AmountMinor: 200, Currency: "USD", PaidAt: paid}))
	require.Len(t, sent, 2)

	require.Equal(t, "receipt_sess_1", sent[0].ID)
	require.Equal(t, "tpl", sent[0].Template)
	require.Equal(t, "prof_1", sent[0].ProfileID, "the person's profile, not the seeker row")
	require.Equal(t, "Starter plan (1 month)", sent[0].Variables["item_name"])
	require.Equal(t, "KES 1,300", sent[0].Variables["amount"])
	require.Equal(t, "3 December 2026", sent[0].Variables["paid_on"])
	require.Equal(t, "3 January 2027", sent[0].Variables["access_until"])
	require.Equal(t, true, sent[0].Variables["renews"])
	require.Equal(t, "https://stawicv.test/dashboard/#billing", sent[0].Variables["dashboard_url"])

	require.Equal(t, "CV ATS Report", sent[1].Variables["item_name"])
	require.Equal(t, "US$2", sent[1].Variables["amount"])
	require.Empty(t, sent[1].Variables["access_until"], "a one-time product has no paid period")

	err := (&v1.ReceiptMailer{Candidates: candidateByID{}, Send: func(context.Context, notify.Message) error { return nil }}).
		SendReceipt(context.Background(), billing.PaymentReceipt{PromptID: "x"})
	require.ErrorIs(t, err, v1.ErrReceiptRecipient)
}
