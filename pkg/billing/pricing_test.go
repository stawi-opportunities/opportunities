package billing_test

import (
	"context"
	"math"
	"math/big"
	"testing"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/ui"
)

func starterPlan(t *testing.T) billing.Plan {
	t.Helper()
	p, ok := billing.PlanByID(billing.PlanStarter)
	require.True(t, ok)
	return p
}

func postingPlan(t *testing.T, id billing.PlanID) billing.Plan {
	t.Helper()
	p, ok := billing.PostingProductByID(id)
	require.True(t, ok, "%s", id)
	return p.Plan
}

// The owner's price table (2026-12-03), charged in whole local units.
func TestPriceFor_ChargesTheCountrysCurrency(t *testing.T) {
	t.Parallel()
	starter, ats := starterPlan(t), billing.ATSReportProduct()
	cases := []struct {
		country      string
		wantCurrency string
		wantStarter  int64
		wantATS      int64
		wantMethods  []string
	}{
		{"KE", "KES", 142900, 91100, []string{"mobile_money"}},
		{"ke", "KES", 142900, 91100, []string{"mobile_money"}},
		{" NG ", "NGN", 1649300, 1049900, []string{"mobile_money"}},
		{"GH", "GHS", 16300, 10300, []string{"mobile_money"}},
		{"UG", "UGX", 4069900, 2624900, []string{"mobile_money"}},
		// Card is charged in USD only: no rand price the card rail cannot take.
		{"ZA", "USD", 1100, 700, []string{"card"}},
		{"FR", "USD", 1100, 700, []string{"card"}},
		{"", "USD", 1100, 700, []string{"card"}},
		{"T1", "USD", 1100, 700, []string{"card"}},
	}
	for _, tc := range cases {
		t.Run(tc.country, func(t *testing.T) {
			t.Parallel()
			p := billing.PriceFor(starter, tc.country)
			require.Equal(t, tc.wantCurrency, p.Currency)
			require.Equal(t, tc.wantStarter, p.AmountMinor)
			require.Equal(t, tc.wantMethods, p.Methods)
			a := billing.PriceFor(ats, tc.country)
			require.Equal(t, tc.wantCurrency, a.Currency)
			require.Equal(t, tc.wantATS, a.AmountMinor)
		})
	}
}

// Card is charged in USD: every locality offers card in USD beside its
// local price, and countries without a locality pay USD by card.
func TestPriceOptions_USDCardWhereNoLocalCard(t *testing.T) {
	t.Parallel()
	starter := starterPlan(t)
	for _, country := range []string{"KE", "GH", "UG", "NG"} {
		opts := billing.PriceOptions(starter, country)
		require.Len(t, opts, 2, country)
		require.NotEqual(t, billing.CurrencyUSD, opts[0].Currency, "%s: local price first", country)
		require.Equal(t, billing.Price{AmountMinor: 1100, Currency: "USD", Methods: []string{"card"}}, opts[1], country)
	}
	for _, country := range []string{"ZA", "US", ""} {
		require.Len(t, billing.PriceOptions(starter, country), 1, country)
	}
}

func TestPriceIn_PayerChoice(t *testing.T) {
	t.Parallel()
	starter := starterPlan(t)
	cases := []struct {
		name, country, currency string
		want                    string
		wantErr                 bool
	}{
		{"default is local", "KE", "", "KES", false},
		{"local named", "KE", "kes", "KES", false},
		{"card in USD in Kenya", "KE", "USD", "USD", false},
		{"card in USD in Uganda", "UG", "usd", "USD", false},
		{"card in USD in Nigeria", "NG", "USD", "USD", false},
		{"no other local currency", "KE", "UGX", "", true},
		{"USD elsewhere", "FR", "USD", "USD", false},
		{"no local currency elsewhere", "FR", "KES", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, err := billing.PriceIn(starter, tc.country, tc.currency)
			if tc.wantErr {
				require.ErrorIs(t, err, billing.ErrCurrencyNotOffered)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, p.Currency)
		})
	}
}

func TestPriceInCurrency_AndMethods(t *testing.T) {
	t.Parallel()
	starter := starterPlan(t)
	p, ok := billing.PriceInCurrency(starter, "kes")
	require.True(t, ok)
	require.Equal(t, int64(142900), p.AmountMinor)
	p, ok = billing.PriceInCurrency(starter, "USD")
	require.True(t, ok)
	require.Equal(t, int64(1100), p.AmountMinor)
	_, ok = billing.PriceInCurrency(starter, "EUR")
	require.False(t, ok)
	require.Equal(t, []string{"mobile_money"}, billing.MethodsFor("KES"))
	require.Equal(t, []string{"mobile_money"}, billing.MethodsFor("NGN"))
	require.Equal(t, billing.CheckoutMethods(), billing.MethodsFor("USD"))
	require.Equal(t, billing.CheckoutMethods(), billing.MethodsFor(""))
	require.Equal(t, []string{"USD", "KES", "NGN", "GHS", "UGX"}, billing.ChargeCurrencies())
}

// Nigeria's checkout asks for mobile money, which is live-only (pawaPay
// offers it only where our account has it enabled and allowed), so the
// pages name no naira method, only card in USD; every other price names all
// of its methods.
func TestPrice_AdvertisedMethods(t *testing.T) {
	t.Parallel()
	starter := starterPlan(t)
	cases := []struct {
		country        string
		wantSession    []string
		wantAdvertised []string
	}{
		{"NG", []string{"mobile_money"}, []string{}},
		{"KE", []string{"mobile_money"}, []string{"mobile_money"}},
		{"ZA", []string{"card"}, []string{"card"}},
		{"FR", []string{"card"}, []string{"card"}},
	}
	for _, tc := range cases {
		t.Run(tc.country, func(t *testing.T) {
			t.Parallel()
			p := billing.PriceFor(starter, tc.country)
			require.Equal(t, tc.wantSession, p.Methods, "what the checkout session asks for")
			require.Equal(t, tc.wantAdvertised, p.AdvertisedMethods(), "what the pages name")
			require.Equal(t, tc.wantSession, p.Methods, "AdvertisedMethods leaves Methods alone")
		})
	}
	for _, country := range []string{"KE", "NG"} {
		usd := billing.PriceOptions(starter, country)[1]
		require.Equal(t, []string{"card"}, usd.AdvertisedMethods(), "%s: card in USD", country)
	}
}

func TestPrice_Amount(t *testing.T) {
	t.Parallel()
	require.Equal(t, "1300.00", billing.Price{AmountMinor: 130000}.Amount())
	require.Equal(t, "21.25", billing.Price{AmountMinor: 2125}.Amount())
	require.Equal(t, "0.05", billing.Price{AmountMinor: 5}.Amount())
}

func TestFormatPrice_WholeAmountsHaveNoDecimals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		minor    int64
		currency string
		want     string
	}{
		{130000, "KES", "KES 1,300"},
		{3700000, "ugx", "UGX 37,000"},
		{33400000, "UGX", "UGX 334,000"},
		{1000, "USD", "US$10"},
		{2125, "USD", "US$21.25"},
		{250, "USD", "US$2.50"},
		{0, "KES", "KES 0"},
		{-130000, "KES", "KES -1,300"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, billing.FormatPrice(tc.minor, tc.currency))
	}
}

// Every local price in plans.json names a priced product or posting unit,
// every locality prices each, card is offered in USD everywhere, and job
// post units keep the Starter ratio within the friendly rounding.
func TestLocalPrices_PlansJSON(t *testing.T) {
	t.Parallel()
	lp, err := billing.ParseLocalPrices(ui.PlansJSON)
	require.NoError(t, err)
	require.Len(t, lp.Localities, 4)

	managed, ok := billing.PlanByID(billing.PlanManaged)
	require.True(t, ok)
	products := []billing.Plan{starterPlan(t), managed, billing.ATSReportProduct()}
	for _, days := range []int{14, 30} {
		products = append(products, postingPlan(t, billing.PostingProductID(days, 1)))
	}
	for _, l := range lp.Localities {
		t.Run(l.Country, func(t *testing.T) {
			require.Len(t, l.Prices, len(products), "a price for every product and unit, nothing else")
			require.True(t, l.USDCard, "%s: card is charged in USD", l.Country)
			opts := billing.PriceOptions(starterPlan(t), l.Country)
			require.Len(t, opts, 2)
			require.Equal(t, billing.CurrencyUSD, opts[1].Currency)
			require.Equal(t, []string{"card"}, opts[1].AdvertisedMethods())
			ratio := float64(l.Prices["starter"]) * 100 / float64(starterPlan(t).USDCents)
			for _, p := range products {
				units, ok := l.Prices[string(p.ID)]
				require.True(t, ok, "%s has no %s price", l.Country, p.ID)
				derived := float64(p.USDCents) / 100 * ratio
				require.InDelta(t, 1, float64(units)/derived, 0.05,
					"%s %s: %d is off the Starter ratio (%.0f)", l.Country, p.ID, units, math.Round(derived))
			}
		})
	}
}

// A posting purchase costs the same multiple of the unit in every currency:
// the local price of n posts of m periods is n × m × the local unit price,
// as the USD price is n × m × the USD unit price.
func TestLocalPrices_PostingIsUnitTimesCount(t *testing.T) {
	t.Parallel()
	for _, l := range billing.Localities() {
		for _, days := range billing.Posting().PostDays() {
			for posts := 1; posts <= billing.Posting().MaxPosts; posts++ {
				p := postingPlan(t, billing.PostingProductID(days, posts))
				product, _ := billing.PostingProductByID(p.ID)
				local, ok := billing.PriceInCurrency(p, l.Currency)
				require.True(t, ok, "%s %s", l.Country, p.ID)
				unit := l.Prices[string(product.UnitID())]
				require.Equal(t, unit*int64(product.Units())*100, local.AmountMinor, "%s %s", l.Country, p.ID)
				usd, ok := billing.PriceInCurrency(p, billing.CurrencyUSD)
				require.True(t, ok)
				require.Equal(t, int64(product.Units())*int64(postingPlan(t, product.UnitID()).USDCents), usd.AmountMinor)
			}
		}
	}
}

func TestParseLocalPrices_Rejects(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"bad country":         `{"localPrices":{"localities":[{"country":"KEN","currency":"KES","paymentMethods":["card"],"prices":{}}]}}`,
		"usd locality":        `{"localPrices":{"localities":[{"country":"KE","currency":"USD","paymentMethods":["card"],"prices":{}}]}}`,
		"repeat country":      `{"localPrices":{"localities":[{"country":"KE","currency":"KES","paymentMethods":["card"]},{"country":"KE","currency":"UGX","paymentMethods":["card"]}]}}`,
		"repeat currency":     `{"localPrices":{"localities":[{"country":"KE","currency":"KES","paymentMethods":["card"]},{"country":"TZ","currency":"KES","paymentMethods":["card"]}]}}`,
		"no methods":          `{"localPrices":{"localities":[{"country":"KE","currency":"KES","paymentMethods":[],"prices":{}}]}}`,
		"unknown live method": `{"localPrices":{"localities":[{"country":"NG","currency":"NGN","paymentMethods":["card"],"liveMethods":["mobile_money"],"prices":{}}]}}`,
		"no card path":        `{"localPrices":{"localities":[{"country":"KE","currency":"KES","paymentMethods":["mobile_money"],"usdCard":false,"prices":{}}]}}`,
		"card only live":      `{"localPrices":{"localities":[{"country":"NG","currency":"NGN","paymentMethods":["mobile_money","card"],"liveMethods":["card"],"prices":{}}]}}`,
		"only live methods":   `{"localPrices":{"localities":[{"country":"NG","currency":"NGN","paymentMethods":["mobile_money"],"liveMethods":["mobile_money"],"usdCard":false,"prices":{}}]}}`,
		"zero price":          `{"localPrices":{"localities":[{"country":"KE","currency":"KES","paymentMethods":["card"],"prices":{"starter":0}}]}}`,
		"not json":            `{`,
	}
	for name, raw := range cases {
		_, err := billing.ParseLocalPrices([]byte(raw))
		require.Error(t, err, name)
	}
	lp, err := billing.ParseLocalPrices([]byte(`{}`))
	require.NoError(t, err)
	require.Empty(t, lp.Localities, "no section: every country pays USD")
}

func TestPayerContext(t *testing.T) {
	t.Parallel()
	require.Equal(t, billing.Payer{}, billing.PayerFromContext(context.Background()))
	ctx := billing.WithPayer(context.Background(), billing.Payer{Country: " ke", Currency: "usd"})
	require.Equal(t, billing.Payer{Country: "KE", Currency: "USD"}, billing.PayerFromContext(ctx))
}

// A Kenyan payer's hosted checkout charges KES on mobile money in the
// product partition; choosing card in USD opens a USD, card-only session.
func TestPaymentGateway_ChargesTheLocalPrice(t *testing.T) {
	t.Parallel()
	partition := billing.Partition{TenantID: "ten_cv", PartitionID: "part_cv"}
	cases := []struct {
		name, country, currency string
		plan                    billing.Plan
		wantAmount, wantCur     string
		wantMinor               int64
		wantMethods             []string
	}{
		{"KE starter", "KE", "", starterPlan(t), "1429.00", "KES", 142900, []string{"mobile_money"}},
		{"KE starter card in USD", "KE", "USD", starterPlan(t), "11.00", "USD", 1100, []string{"card"}},
		{"KE report", "KE", "", billing.ATSReportProduct(), "911.00", "KES", 91100, []string{"mobile_money"}},
		{"KE 14-day post", "KE", "", postingPlan(t, "post_14d"), "919.00", "KES", 91900, []string{"mobile_money"}},
		{"KE 1 job × 3 months", "KE", "", postingPlan(t, "post_90d"), "5007.00", "KES", 500700, []string{"mobile_money"}},
		{"KE 3 jobs × 1 month", "KE", "", postingPlan(t, "post_30d_x3"), "5007.00", "KES", 500700, []string{"mobile_money"}},
		{"KE 4 jobs × 14 days", "KE", "", postingPlan(t, "post_14d_x4"), "3676.00", "KES", 367600, []string{"mobile_money"}},
		{"KE 3 jobs × 1 month card in USD", "KE", "USD", postingPlan(t, "post_30d_x3"), "39.00", "USD", 3900, []string{"card"}},
		{"UG 2 jobs × 2 months", "UG", "", postingPlan(t, "post_60d_x2"), "192788.00", "UGX", 19278800, []string{"mobile_money"}},
		{"NG 3 jobs × 1 month", "NG", "", postingPlan(t, "post_30d_x3"), "58503.00", "NGN", 5850300, []string{"mobile_money"}},
		{"NG starter", "NG", "", starterPlan(t), "16493.00", "NGN", 1649300, []string{"mobile_money"}},
		{"NG report", "NG", "", billing.ATSReportProduct(), "10499.00", "NGN", 1049900, []string{"mobile_money"}},
		{"NG report card in USD", "NG", "USD", billing.ATSReportProduct(), "7.00", "USD", 700, []string{"card"}},
		{"ZA 1 job × 1 month", "ZA", "", postingPlan(t, "post_30d"), "13.00", "USD", 1300, []string{"card"}},
		{"FR report", "FR", "", billing.ATSReportProduct(), "7.00", "USD", 700, []string{"card"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fc := &fakeCheckout{create: billing.CreateHostedSessionResult{Ref: "s", PageURL: "https://pay.test/c/s"}}
			g := billing.NewPaymentGatewayWithCheckout(nil, fc, billing.GatewayOptions{
				PublicSiteURL: "https://stawicv.test", Partition: partition,
			})
			res, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
				CandidateID: "c1", Plan: tc.plan, Country: tc.country, Currency: tc.currency,
			})
			require.NoError(t, err)
			require.Equal(t, tc.wantAmount, fc.last.Amount)
			require.Equal(t, tc.wantCur, fc.last.Currency)
			require.Equal(t, tc.wantMethods, fc.last.Methods)
			require.Equal(t, "ten_cv", fc.last.TenantID)
			require.Equal(t, "part_cv", fc.last.PartitionID)
			require.Equal(t, tc.wantMinor, res.AmountMinor)
			require.Equal(t, tc.wantCur, res.Currency)
			wantItem := ""
			if tc.wantCur == "USD" && billing.IsOneTimeProduct(tc.plan.ID) {
				wantItem = "cv_report"
				if billing.IsPostingProduct(tc.plan.ID) {
					wantItem = "job_post"
				}
			}
			require.Equal(t, wantItem, fc.last.Metadata["product_id"],
				"the item the card checkout charges by amount, on USD sessions only")
		})
	}

	fc := &fakeCheckout{}
	g := billing.NewPaymentGatewayWithCheckout(nil, fc, billing.GatewayOptions{})
	_, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
		CandidateID: "c1", Plan: starterPlan(t), Country: "NG", Currency: "UGX",
	})
	require.ErrorIs(t, err, billing.ErrCurrencyNotOffered)
	require.Empty(t, fc.last.OrderRef, "no session is opened for a currency not offered")
}

// Without a configured partition the session takes the caller's tenancy;
// with neither, it carries none (checkout's own).
func TestPaymentGateway_SessionTenancyFallsBackToClaims(t *testing.T) {
	t.Parallel()
	fc := &fakeCheckout{create: billing.CreateHostedSessionResult{Ref: "s", PageURL: "https://pay.test/c/s"}}
	g := billing.NewPaymentGatewayWithCheckout(nil, fc, billing.GatewayOptions{})
	claims := &security.AuthenticationClaims{TenantID: "ten_jwt", PartitionID: "part_jwt"}
	_, err := g.CreateCheckout(claims.ClaimsToContext(context.Background()), billing.CheckoutRequest{CandidateID: "c", Plan: starterPlan(t)})
	require.NoError(t, err)
	require.Equal(t, "ten_jwt", fc.last.TenantID)
	require.Equal(t, "part_jwt", fc.last.PartitionID)

	_, err = g.CreateCheckout(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: starterPlan(t)})
	require.NoError(t, err)
	require.Empty(t, fc.last.TenantID)
	require.Empty(t, fc.last.PartitionID)
}

func TestCurrencyFor_AndUSDCardOffered(t *testing.T) {
	t.Parallel()
	cases := []struct {
		country, currency string
		usdCard           bool
	}{
		{"KE", "KES", true}, {"gh", "GHS", true}, {"UG", "UGX", true},
		{"NG", "NGN", true}, {"ZA", "USD", false}, {"FR", "USD", false}, {"", "USD", false},
	}
	for _, tc := range cases {
		require.Equal(t, tc.currency, billing.CurrencyFor(tc.country), tc.country)
		require.Equal(t, tc.usdCard, billing.USDCardOffered(tc.country), tc.country)
	}
}

// Local prices are the owner's prime whole numbers (2026-12-19): the earlier
// price scaled by its USD change, to the nearest prime.
func TestLocalPrices_AreTheOwnersPrimes(t *testing.T) {
	t.Parallel()
	want := map[string][5]int64{ // Starter, Managed, CV report, 14 days, a month
		"KE": {1429, 12601, 911, 919, 1669},
		"NG": {16493, 145441, 10499, 10499, 19501},
		"GH": {163, 1439, 103, 103, 193},
		"UG": {40699, 358901, 26249, 25819, 48197},
	}
	for country, prices := range want {
		for i, id := range []billing.PlanID{"starter", "managed", "ats_report", "post_14d", "post_30d"} {
			p, ok := billing.ProductByID(id)
			require.True(t, ok)
			got := billing.PriceFor(p, country)
			require.Equal(t, prices[i]*100, got.AmountMinor, "%s %s", country, id)
			require.True(t, big.NewInt(prices[i]).ProbablyPrime(0), "%s %s: %d", country, id, prices[i])
		}
	}
}
