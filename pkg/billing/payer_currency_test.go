package billing_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
)

// Mobile money as the rail reports it in our setup: Uganda and Ghana, not
// Kenya.
var ugGhMobileMoney = []billing.MobileMoneyLocality{
	{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}},
	{Country: "GH", Prefix: "233", Currencies: []string{"GHS"}},
}

// reach is a payer with these phones on their profile, where mobileMoney
// collects, at the rates of billingtest.
func reach(mobileMoney []billing.MobileMoneyLocality, phones ...string) billing.PayerReach {
	return billing.PayerReach{
		Market: billing.Market{Rates: fx.NewTable(billingtest.Quotes(), time.Now()), MobileMoney: mobileMoney},
		Phones: phones,
	}
}

func anonymous(mobileMoney []billing.MobileMoneyLocality) billing.PayerReach {
	p := reach(mobileMoney)
	p.Anonymous = true
	return p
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
			reach(ugGhMobileMoney, kePhone), "USD", false, nil},
		{"UG with phone: UGX", "UG", "", "",
			reach(ugGhMobileMoney, ugPhone), "UGX", false, nil},
		{"UG number written 00-international: UGX", "UG", "", "",
			reach(ugGhMobileMoney, "00256700000001"), "UGX", false, nil},
		{"UG email-only: USD", "UG", "", "",
			reach(ugGhMobileMoney), "USD", false, nil},
		{"UG with a Kenyan number only: USD", "UG", "", "",
			reach(ugGhMobileMoney, kePhone), "USD", false, nil},
		{"UG with phone, capability unknown: USD", "UG", "", "",
			billing.PayerReach{Phones: []string{ugPhone}}, "USD", false, nil},
		{"UG with phone, rail lists UG in another currency: USD", "UG", "", "",
			reach([]billing.MobileMoneyLocality{{Country: "UG", Prefix: "256", Currencies: []string{"USD"}}}, ugPhone), "USD", false, nil},
		{"UG with phone, locality named only by prefix: UGX", "UG", "", "",
			reach([]billing.MobileMoneyLocality{{Prefix: "256", Currencies: []string{"UGX"}}}, ugPhone), "UGX", false, nil},
		{"US: USD", "US", "", "",
			reach(ugGhMobileMoney, "+15550000000"), "USD", false, nil},
		{"no country: USD", "", "", "", billing.PayerReach{}, "USD", false, nil},
		{"ZA email-only: USD (card is charged in USD)", "ZA", "", "", billing.PayerReach{}, "USD", false, nil},
		{"NG email-only: USD (mobile money cannot reach them)", "NG", "", "", billing.PayerReach{}, "USD", false, nil},
		{"explicit UGX honoured for a UG phone", "UG", "UGX", "",
			reach(ugGhMobileMoney, ugPhone), "UGX", false, nil},
		{"explicit KES with no method: USD", "KE", "KES", "",
			reach(ugGhMobileMoney, kePhone), "USD", false, nil},
		{"explicit UGX for email-only: USD", "UG", "ugx", "",
			reach(ugGhMobileMoney), "USD", false, nil},
		{"explicit USD from a UG phone", "UG", "USD", "",
			reach(ugGhMobileMoney, ugPhone), "USD", false, nil},
		{"explicit currency not offered", "ZA", "ZAR", "", billing.PayerReach{}, "", false, billing.ErrCurrencyNotOffered},
		{"preferred KES with no method: USD, not preferred", "KE", "", "KES",
			reach(ugGhMobileMoney, kePhone), "USD", false, nil},
		{"preferred USD from a UG phone", "UG", "", "USD",
			reach(ugGhMobileMoney, ugPhone), "USD", true, nil},
		{"anonymous UG visitor: UGX", "UG", "", "",
			anonymous(ugGhMobileMoney), "UGX", false, nil},
		{"anonymous KE visitor: USD", "KE", "", "",
			anonymous(ugGhMobileMoney), "USD", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := billing.ChoosePayerPrice(starterPlan(t), tc.country, billing.PriceAsk{Currency: tc.requested, Preferred: tc.preferred}, tc.payer)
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
			got, err := billing.ChoosePayerPrice(plan, country, billing.PriceAsk{}, reach(mobileMoney))
			require.NoError(t, err)
			require.Equal(t, billing.CurrencyUSD, got.Currency, "%s in %q", plan.ID, country)
			require.Contains(t, got.Methods, "card", "%s in %q", plan.ID, country)
		}
	}
}

// The rate changed between the page and the checkout. The amount shown holds
// for fx.HonourWindow after its rate was replaced, whichever way the rate
// moved; after that, or when the payer can no longer pay in their currency,
// the new price comes back to be shown and nothing is charged.
func TestChoosePayerPrice_ChargesTheAmountShown(t *testing.T) {
	t.Parallel()
	now := time.Now()
	ago := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	ugMoney := billing.StaticMobileMoney{{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}}}
	const phone = "+256700000001"
	quotes := []fx.Quote{
		{Currency: "UGX", RateID: "r3", Micros: 4_400_000_000, At: now.Add(-time.Hour)},
		{Currency: "UGX", RateID: "r2", Micros: 4_300_000_000, At: now.Add(-25 * time.Hour), ReplacedAt: ago(-time.Hour)},
		{Currency: "UGX", RateID: "r1", Micros: 4_500_000_000, At: now.Add(-49 * time.Hour), ReplacedAt: ago(-25 * time.Hour)},
	}
	at := func(phones ...string) billing.PayerReach {
		return billing.PayerReach{Market: billing.Market{Rates: fx.NewTable(quotes, now), MobileMoney: ugMoney}, Phones: phones}
	}
	for _, tc := range []struct {
		name      string
		ask       billing.PriceAsk
		payer     billing.PayerReach
		wantPrice string
		wantErr   error
	}{
		{"current rate", billing.PriceAsk{Currency: "UGX", RateID: "r3"}, at(phone), "UGX 48,400", nil},
		{"replaced an hour ago, now dearer: the amount shown", billing.PriceAsk{Currency: "UGX", RateID: "r2"}, at(phone), "UGX 47,300", nil},
		{"replaced more than a day ago", billing.PriceAsk{Currency: "UGX", RateID: "r1"}, at(phone), "UGX 48,400", billing.ErrPriceChanged},
		{"unknown rate", billing.PriceAsk{Currency: "UGX", RateID: "made-up"}, at(phone), "UGX 48,400", billing.ErrPriceChanged},
		{"shown nothing", billing.PriceAsk{Currency: "UGX"}, at(phone), "UGX 48,400", nil},
		{"no phone mobile money can charge", billing.PriceAsk{Currency: "UGX", RateID: "r3"}, at(), "US$11", billing.ErrPriceChanged},
		{"no usable rate", billing.PriceAsk{Currency: "UGX", RateID: "r3"},
			billing.PayerReach{Market: billing.Market{MobileMoney: ugMoney}, Phones: []string{phone}}, "US$11", billing.ErrPriceChanged},
		{"chose card", billing.PriceAsk{Currency: "USD", RateID: "r1"}, at(phone), "US$11", nil},
		{"preferred UGX at the amount shown", billing.PriceAsk{Preferred: "UGX", RateID: "r2"}, at(phone), "UGX 47,300", nil},
	} {
		got, err := billing.ChoosePayerPrice(starterPlan(t), "UG", tc.ask, tc.payer)
		require.ErrorIs(t, err, tc.wantErr, tc.name)
		require.Equal(t, tc.wantPrice, billing.FormatPrice(got.AmountMinor, got.Currency), tc.name)
	}
}
