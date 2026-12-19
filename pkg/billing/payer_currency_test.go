package billing_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// Mobile money as the rail reports it in our setup: Uganda and Ghana, not
// Kenya.
var ugGhMobileMoney = []billing.MobileMoneyLocality{
	{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}},
	{Country: "GH", Prefix: "233", Currencies: []string{"GHS"}},
}

// The checkout currency follows the method that can charge the payer:
// local (mobile money, number prefilled) only for a phone where mobile money
// collects; else USD (card). Never a currency no method collects.
func TestChoosePayerPrice(t *testing.T) {
	t.Parallel()
	const (
		kePhone = "+254700000001"
		ugPhone = "+256 700 000001"
	)
	cases := []struct {
		name                          string
		country, requested, preferred string
		payer                         billing.PayerReach
		wantCurrency                  string
		wantPreferred                 bool
		wantErr                       error
	}{
		{"KE with phone, no mobile money in KE: USD", "KE", "", "",
			billing.PayerReach{Phones: []string{kePhone}, MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"UG with phone: UGX", "UG", "", "",
			billing.PayerReach{Phones: []string{ugPhone}, MobileMoney: ugGhMobileMoney}, "UGX", false, nil},
		{"UG number written 00-international: UGX", "UG", "", "",
			billing.PayerReach{Phones: []string{"00256700000001"}, MobileMoney: ugGhMobileMoney}, "UGX", false, nil},
		{"UG email-only: USD", "UG", "", "",
			billing.PayerReach{MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"UG with a Kenyan number only: USD", "UG", "", "",
			billing.PayerReach{Phones: []string{kePhone}, MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"UG with phone, capability unknown: USD", "UG", "", "",
			billing.PayerReach{Phones: []string{ugPhone}}, "USD", false, nil},
		{"UG with phone, rail lists UG in another currency: USD", "UG", "", "",
			billing.PayerReach{Phones: []string{ugPhone}, MobileMoney: []billing.MobileMoneyLocality{{Country: "UG", Prefix: "256", Currencies: []string{"USD"}}}}, "USD", false, nil},
		{"UG with phone, locality named only by prefix: UGX", "UG", "", "",
			billing.PayerReach{Phones: []string{ugPhone}, MobileMoney: []billing.MobileMoneyLocality{{Prefix: "256", Currencies: []string{"UGX"}}}}, "UGX", false, nil},
		{"US: USD", "US", "", "",
			billing.PayerReach{Phones: []string{"+15550000000"}, MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"no country: USD", "", "", "", billing.PayerReach{}, "USD", false, nil},
		{"ZA email-only: USD (card is charged in USD)", "ZA", "", "", billing.PayerReach{}, "USD", false, nil},
		{"NG email-only: USD (mobile money cannot reach them)", "NG", "", "", billing.PayerReach{}, "USD", false, nil},
		{"explicit UGX honoured for a UG phone", "UG", "UGX", "",
			billing.PayerReach{Phones: []string{ugPhone}, MobileMoney: ugGhMobileMoney}, "UGX", false, nil},
		{"explicit KES with no method: USD", "KE", "KES", "",
			billing.PayerReach{Phones: []string{kePhone}, MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"explicit UGX for email-only: USD", "UG", "ugx", "",
			billing.PayerReach{MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"explicit USD from a UG phone", "UG", "USD", "",
			billing.PayerReach{Phones: []string{ugPhone}, MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"explicit currency not offered", "ZA", "ZAR", "", billing.PayerReach{}, "", false, billing.ErrCurrencyNotOffered},
		{"preferred KES with no method: USD, not preferred", "KE", "", "KES",
			billing.PayerReach{Phones: []string{kePhone}, MobileMoney: ugGhMobileMoney}, "USD", false, nil},
		{"preferred USD from a UG phone", "UG", "", "USD",
			billing.PayerReach{Phones: []string{ugPhone}, MobileMoney: ugGhMobileMoney}, "USD", true, nil},
		{"anonymous UG visitor: UGX", "UG", "", "",
			billing.PayerReach{Anonymous: true, MobileMoney: ugGhMobileMoney}, "UGX", false, nil},
		{"anonymous KE visitor: USD", "KE", "", "",
			billing.PayerReach{Anonymous: true, MobileMoney: ugGhMobileMoney}, "USD", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := billing.ChoosePayerPrice(starterPlan(t), tc.country, tc.requested, tc.preferred, tc.payer)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantCurrency, got.Currency)
			require.Equal(t, tc.wantPreferred, got.Preferred)
			require.Positive(t, got.AmountMinor)
			require.NotEmpty(t, got.Methods)
		})
	}
}

func TestHTTPMobileMoneyCapability(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"route":"pawapay","method_type":"mobile_money","localities":[{"country":"UG","prefix":"256","currencies":["UGX"]}]}`))
	}))
	t.Cleanup(srv.Close)

	ctx := context.Background()
	c := billing.NewHTTPMobileMoneyCapability(srv.URL)
	want := []billing.MobileMoneyLocality{{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}}}
	require.Equal(t, want, c.Localities(ctx))
	require.Equal(t, want, c.Localities(ctx), "cached")
	require.EqualValues(t, 1, calls.Load())

	require.Nil(t, billing.NewHTTPMobileMoneyCapability("  "), "no URL: no capability")
	var none *billing.HTTPMobileMoneyCapability
	require.Empty(t, none.Localities(ctx))

	fail.Store(true)
	down := billing.NewHTTPMobileMoneyCapability(srv.URL)
	require.Empty(t, down.Localities(ctx), "unread with no earlier answer: mobile money unavailable")
}

// A buyer in any country, with no phone mobile money serves, can always pay:
// every product is priced in USD, by card.
func TestChoosePayerPrice_EveryCountryCanPayByCard(t *testing.T) {
	t.Parallel()
	plans := append(billing.Catalog(), billing.ATSReportProduct())
	for _, p := range billing.Posting().Products() {
		plans = append(plans, p.Plan)
	}
	mobileMoney := billing.StaticMobileMoney{{Country: "KE", Prefix: "254", Currencies: []string{"KES"}}}.Localities(t.Context())
	countries := []string{""}
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			countries = append(countries, string([]rune{a, b}))
		}
	}
	for _, plan := range plans {
		for _, country := range countries {
			got, err := billing.ChoosePayerPrice(plan, country, "", "", billing.PayerReach{MobileMoney: mobileMoney})
			require.NoError(t, err)
			require.Equal(t, billing.CurrencyUSD, got.Currency, "%s in %q", plan.ID, country)
			require.Contains(t, got.Methods, "card", "%s in %q", plan.ID, country)
		}
	}
}
