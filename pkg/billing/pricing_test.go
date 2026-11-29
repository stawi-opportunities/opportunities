package billing_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

func TestChargeFor(t *testing.T) {
	starter, _ := billing.PlanByID(billing.PlanStarter)
	managed, _ := billing.PlanByID(billing.PlanManaged)
	ats := billing.ATSReportProduct()
	tests := []struct {
		name    string
		plan    billing.Plan
		country string
		want    billing.Charge
	}{
		{"Kenya starter in KES", starter, "KE", billing.Charge{Amount: "1300.00", Currency: "KES"}},
		{"Nigeria managed in NGN", managed, "ng", billing.Charge{Amount: "300000.00", Currency: "NGN"}},
		{"Ghana ATS report in GHS", ats, " GH ", billing.Charge{Amount: "30.00", Currency: "GHS"}},
		{"Uganda starter in UGX", starter, "UG", billing.Charge{Amount: "37000.00", Currency: "UGX"}},
		{"South Africa managed in ZAR", managed, "ZA", billing.Charge{Amount: "3700.00", Currency: "ZAR"}},
		{"elsewhere in USD", starter, "US", billing.Charge{Amount: "10.00", Currency: "USD"}},
		{"unknown country in USD", managed, "", billing.Charge{Amount: "200.00", Currency: "USD"}},
		{"Tanzania (no local price) in USD", ats, "TZ", billing.Charge{Amount: "2.00", Currency: "USD"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, billing.ChargeFor(tt.plan, tt.country))
		})
	}
}

func TestEveryLocalCurrencyPricesEveryPlan(t *testing.T) {
	plans := append(billing.Catalog(), billing.ATSReportProduct())
	for country, currency := range billing.LocalCurrencies() {
		for _, p := range plans {
			c := billing.ChargeFor(p, country)
			assert.Equal(t, currency, c.Currency, "%s %s must be priced locally", country, p.ID)
		}
	}
}

func TestHostedCheckoutChargesLocally(t *testing.T) {
	tests := []struct {
		name        string
		country     string
		wantAmount  string
		wantCur     string
		wantMethods any
	}{
		// A local currency offers every routed method for it (mobile money,
		// bank transfer, card where Fincra takes it).
		{"Kenya: KES, all methods", "KE", "1300.00", "KES", nil},
		{"elsewhere: USD card", "FR", "10.00", "USD", []any{"card"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body map[string]any
			srv := checkoutStub(t, &body)
			gw := billing.NewPaymentGateway(nil, billing.GatewayOptions{
				PublicSiteURL: "https://stawicv.com", CheckoutServiceURI: srv.URL, CheckoutInternalToken: "token",
			})
			starter, _ := billing.PlanByID(billing.PlanStarter)

			res, err := gw.CreateCheckout(context.Background(), billing.CheckoutRequest{
				CandidateID: "cand-1", ProfileID: "prof-1", Plan: starter, Country: tt.country,
			})

			require.NoError(t, err)
			assert.Equal(t, tt.wantAmount, body["amount"])
			assert.Equal(t, tt.wantCur, body["currency"])
			assert.Equal(t, tt.wantMethods, body["methods"])
			assert.Equal(t, tt.wantAmount, res.Amount)
			assert.Equal(t, tt.wantCur, res.Currency)
			meta, _ := body["metadata"].(map[string]any)
			assert.Equal(t, "1000", meta["usd_cents"], "the catalog price travels with the session")
		})
	}
}

func TestChargeOptionsOfferUSDCardBesideTheLocalPrice(t *testing.T) {
	starter, _ := billing.PlanByID(billing.PlanStarter)
	assert.Equal(t, []billing.Charge{{Amount: "1300.00", Currency: "KES"}, {Amount: "10.00", Currency: "USD"}},
		billing.ChargeOptions(starter, "KE"))
	assert.Equal(t, []billing.Charge{{Amount: "10.00", Currency: "USD"}}, billing.ChargeOptions(starter, "FR"))
	assert.Equal(t, billing.Charge{Amount: "10.00", Currency: "USD"}, billing.ChargeIn(starter, "KE", "usd"))
	assert.Equal(t, billing.Charge{Amount: "1300.00", Currency: "KES"}, billing.ChargeIn(starter, "KE", ""))
	assert.Equal(t, billing.Charge{Amount: "1300.00", Currency: "KES"}, billing.ChargeIn(starter, "KE", "EUR"), "an unknown choice is the default")
}

func TestHostedCheckoutUSDCardForAKenyanPayer(t *testing.T) {
	var body map[string]any
	srv := checkoutStub(t, &body)
	gw := billing.NewPaymentGateway(nil, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.com", CheckoutServiceURI: srv.URL, CheckoutInternalToken: "token",
	})
	starter, _ := billing.PlanByID(billing.PlanStarter)

	res, err := gw.CreateCheckout(context.Background(), billing.CheckoutRequest{
		CandidateID: "cand-1", ProfileID: "prof-1", Plan: starter, Country: "KE", Currency: "USD",
	})

	require.NoError(t, err)
	assert.Equal(t, "10.00", body["amount"])
	assert.Equal(t, "USD", body["currency"])
	assert.Equal(t, []any{"card"}, body["methods"])
	assert.Equal(t, "USD", res.Currency)
}
