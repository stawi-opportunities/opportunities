package v1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// everywhereMobileMoney is a mobile money rail serving every locality.
var everywhereMobileMoney = billing.StaticMobileMoney{
	{Country: "KE", Prefix: "254", Currencies: []string{"KES"}},
	{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}},
	{Country: "GH", Prefix: "233", Currencies: []string{"GHS"}},
	{Country: "NG", Prefix: "234", Currencies: []string{"NGN"}},
}

// prodMobileMoney is the rail as it is in our setup: no Kenya.
var prodMobileMoney = billing.StaticMobileMoney{
	{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}},
	{Country: "GH", Prefix: "233", Currencies: []string{"GHS"}},
}

// phonesOf answers every profile with the same phone numbers.
type phonesOf []string

func (p phonesOf) PayerPhones(context.Context, string) []string { return p }

// The checkout currency is one a method can collect from the payer: local
// (mobile money, prefilled) for a phone where mobile money collects, else
// USD (card), whether or not the client named a currency.
func TestCheckoutHandler_PayerCurrency(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, country, body string
		phones              phonesOf
		mm                  billing.MobileMoneyCapability
		wantCurrency        string
	}{
		{"KE phone, no mobile money in KE: USD", "KE", `{"plan_id":"starter"}`, phonesOf{"+254700000001"}, prodMobileMoney, "USD"},
		{"UG phone: UGX", "UG", `{"plan_id":"starter"}`, phonesOf{"+256700000001"}, prodMobileMoney, "UGX"},
		{"UG email-only: USD", "UG", `{"plan_id":"starter"}`, nil, prodMobileMoney, "USD"},
		{"UG phone, capability unconfigured: USD", "UG", `{"plan_id":"starter"}`, phonesOf{"+256700000001"}, nil, "USD"},
		{"US: USD", "US", `{"plan_id":"starter"}`, phonesOf{"+15550000000"}, prodMobileMoney, "USD"},
		{"explicit KES with no method: USD", "KE", `{"plan_id":"starter","currency":"KES"}`, phonesOf{"+254700000001"}, prodMobileMoney, "USD"},
		{"explicit USD from a UG phone", "UG", `{"plan_id":"starter","currency":"USD"}`, phonesOf{"+256700000001"}, prodMobileMoney, "USD"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gw := &stubGateway{}
			deps := v1.CheckoutDeps{Gateway: gw, Phones: tc.phones, MobileMoney: tc.mm}
			h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(deps))
			req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", tc.body)
			req.Header.Set("CF-IPCountry", tc.country)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tc.wantCurrency, gw.lastReq.Currency)
		})
	}
}

// The plans show the price checkout will charge the caller: USD for a
// Kenyan (no mobile money in Kenya) and for a Ugandan without a phone, with
// the local price still listed.
func TestPlansHandler_PayerCurrency(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, profile, country string
		phones                 phonesOf
		wantCurrency           string
	}{
		{"anonymous Kenyan", "", "KE", nil, "USD"},
		{"anonymous Ugandan", "", "UG", nil, "UGX"},
		{"Ugandan with a phone", "prof_1", "UG", phonesOf{"+256700000001"}, "UGX"},
		{"Ugandan, email only", "prof_1", "UG", nil, "USD"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := httpmw.OptionalCandidateAuth(nil)(v1.PlansHandler(v1.PlansDeps{Phones: tc.phones, MobileMoney: prodMobileMoney}))
			req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
			req.Header.Set("CF-IPCountry", tc.country)
			if tc.profile != "" {
				req.Header.Set("X-Profile-ID", tc.profile)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			var body struct {
				Currency string       `json:"currency"`
				Plans    []pricedPlan `json:"plans"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, tc.wantCurrency, body.Currency)
			require.Equal(t, tc.wantCurrency, body.Plans[0].Price.Currency)
			require.Len(t, body.Plans[0].Prices, 2, "local and card in USD both listed")
		})
	}
}
