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
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// A card price is shown with roughly what it is in the visitor's own
// currency; where mobile money is offered the exact local amount is the
// price and nothing is approximate. In dollar countries, and without a
// usable rate, there is no second figure.
func TestPlansHandler_About(t *testing.T) {
	t.Parallel()
	stale := fx.Fixed(fx.NewTable([]fx.Quote{{Currency: "EUR", RateID: "old", Micros: 933_670, At: time.Now().Add(-fx.MaxAge - time.Hour)}}, time.Now()))
	for _, tc := range []struct {
		country string
		markets billing.Markets
		about   bool
		price   string
	}{
		{"DE", billingtest.Markets(), true, "US$11"},
		{"IN", billingtest.Markets(), true, "US$11"},
		{"BR", billingtest.Markets(), true, "US$11"},
		{"JP", billingtest.Markets(), true, "US$11"},
		{"KE", billingtest.Markets(), false, "KES 1,433"},
		{"KE", billing.Markets{Rates: billingtest.Rates()}, true, "US$11"},
		{"US", billingtest.Markets(), false, "US$11"},
		{"XX", billingtest.Markets(), false, "US$11"},
		{"", billingtest.Markets(), false, "US$11"},
		{"DE", billing.Markets{Rates: stale}, false, "US$11"},
		{"DE", billing.Markets{}, false, "US$11"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
		req.Header.Set("CF-IPCountry", tc.country)
		rec := httptest.NewRecorder()
		v1.PlansHandler(v1.PlansDeps{Markets: tc.markets}).ServeHTTP(rec, req)
		type product struct {
			ID    string `json:"id"`
			About string `json:"about"`
			Price struct {
				Display string `json:"display"`
				RateID  string `json:"rate_id"`
			} `json:"price"`
			Prices []json.RawMessage `json:"prices"`
		}
		var body struct {
			Plans     []product `json:"plans"`
			ATSReport product   `json:"ats_report"`
			Posts     []product `json:"posts"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, tc.price, body.Plans[0].Price.Display, tc.country)
		require.Equal(t, tc.price != "US$11", body.Plans[0].Price.RateID == billingtest.RateID, tc.country)
		require.NotEmpty(t, body.Posts)
		for _, p := range append(append(body.Plans, body.ATSReport), body.Posts...) {
			require.Equal(t, tc.about, p.About != "", "%s %s: %q", tc.country, p.ID, p.About)
			require.LessOrEqual(t, len(p.Prices), 2, "never more than two ways to pay")
		}
	}
}

// The amount the page showed is the amount charged, or nothing is started
// and the answer holds the new price: one more tap, no reload.
func TestCheckoutHandler_PriceChanged(t *testing.T) {
	t.Parallel()
	post := func(body string, markets billing.Markets) (*httptest.ResponseRecorder, *stubGateway) {
		gw := &stubGateway{}
		h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(v1.CheckoutDeps{Gateway: gw,
			Phones: phonesOf{"+254700000001"}, Markets: markets}))
		req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", body)
		req.Header.Set("CF-IPCountry", "KE")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec, gw
	}
	rec, gw := post(`{"plan_id":"starter","currency":"KES","rate_id":"`+billingtest.RateID+`"}`, billingtest.Markets())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, int64(143300), gw.lastReq.Price.AmountMinor)

	for name, tc := range map[string]struct {
		markets billing.Markets
		display string
	}{
		"rate replaced long ago":  {billingtest.Markets(), "KES 1,433"},
		"no usable rate any more": {billing.Markets{MobileMoney: billingtest.MobileMoney()}, "US$11"},
	} {
		rec, gw := post(`{"plan_id":"starter","currency":"KES","rate_id":"r-long-gone"}`, tc.markets)
		require.Equal(t, http.StatusConflict, rec.Code, name)
		require.Empty(t, gw.lastReq.CandidateID, "%s: nothing is started", name)
		var body struct {
			Title string    `json:"title"`
			Price planPrice `json:"price"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, "price_changed", body.Title, name)
		require.Equal(t, tc.display, body.Price.Display, name)
	}
}

// The rates reach the ATS service with their ids, so a post is charged in
// the table a plan is, and a rate shown yesterday is still honoured.
func TestRatesHandler_ServesOtherServices(t *testing.T) {
	t.Parallel()
	now := time.Now()
	replaced := now.Add(-time.Hour)
	quotes := append(billingtest.Quotes(), fx.Quote{Currency: "KES", RateID: "r-yesterday", Micros: 129_000_000,
		At: now.Add(-25 * time.Hour), ReplacedAt: &replaced})
	srv := httptest.NewServer(v1.RatesHandler(fx.Fixed(fx.NewTable(quotes, now))))
	t.Cleanup(srv.Close)

	table := fx.NewHTTPReader(srv.URL).Table(context.Background())
	rate, ok := table.Rate("KES")
	require.True(t, ok)
	require.Equal(t, int64(1433), rate.Units(1100))
	shown, ok := table.Shown("KES", "r-yesterday")
	require.True(t, ok)
	require.Equal(t, int64(1419), shown.Units(1100))
}
