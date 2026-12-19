package v1_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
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
// country, the default first; the USD fields stay for older clients. The
// methods are those the pages may name: Nigeria's mobile money is live-only
// (offered on the checkout page where pawaPay allows), so NGN names none and
// card is offered in USD beside it.
func TestPlansHandler_PricesForTheCallersCountry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		country, wantCurrency, wantStarter, wantATS string
		wantOptions                                 int
		wantMethods                                 []string
	}{
		{"KE", "KES", "KES 1,429", "KES 911", 2, []string{"mobile_money"}},
		{"UG", "UGX", "UGX 40,699", "UGX 26,249", 2, []string{"mobile_money"}},
		{"NG", "NGN", "NGN 16,493", "NGN 10,499", 2, []string{}},
		{"FR", "USD", "US$11", "US$7", 1, []string{"card"}},
		{"", "USD", "US$11", "US$7", 1, []string{"card"}},
	}
	for _, tc := range cases {
		t.Run(tc.country, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
			req.Header.Set("CF-IPCountry", tc.country)
			rec := httptest.NewRecorder()
			v1.PlansHandler(v1.PlansDeps{MobileMoney: everywhereMobileMoney}).ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "private", rec.Header().Get("Cache-Control"), "priced per country: never shared")
			var body struct {
				Country   string       `json:"country"`
				Currency  string       `json:"currency"`
				Plans     []pricedPlan `json:"plans"`
				ATSReport pricedPlan   `json:"ats_report"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, tc.wantCurrency, body.Currency)
			require.Equal(t, "starter", body.Plans[0].ID)
			require.Equal(t, 1100, body.Plans[0].USDCents)
			require.Equal(t, tc.wantStarter, body.Plans[0].Price.Display)
			require.Equal(t, tc.wantMethods, body.Plans[0].Price.Methods)
			require.Equal(t, tc.wantMethods, body.ATSReport.Price.Methods)
			require.Len(t, body.Plans[0].Prices, tc.wantOptions)
			require.Equal(t, body.Plans[0].Price, body.Plans[0].Prices[0])
			if tc.wantOptions == 2 {
				require.Equal(t, planPrice{AmountMinor: 1100, Currency: "USD", Display: "US$11", Methods: []string{"card"}},
					body.Plans[0].Prices[1])
			}
			require.Equal(t, "ats_report", body.ATSReport.ID)
			require.Equal(t, tc.wantATS, body.ATSReport.Price.Display)
			require.Equal(t, "managed", body.Plans[1].ID)
			require.Equal(t, 9700, body.Plans[1].USDCents)
			require.Equal(t, body.Plans[0].Price.Currency, body.Plans[1].Price.Currency, "both plans in the caller's currency")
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
	req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", `{"plan_id":"starter","currency":"KES"}`)
	req.Header.Set("CF-IPCountry", "US")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "currency_not_offered")
	require.Empty(t, gw.lastReq.CandidateID, "the gateway is not called")

	gw = &stubGateway{createResult: billing.CheckoutResult{Status: billing.StatusFailed, Route: billing.RouteCheckout,
		Error: "declined", AmountMinor: 1100, Currency: "USD"}}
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
	require.InDelta(t, 1100, out["amount_minor"], 0)
	require.InDelta(t, 11, out["amount"], 0)
}
