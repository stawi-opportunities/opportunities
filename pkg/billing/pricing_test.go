package billing_test

import (
	"context"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/ui"
)

func starterPlan(t *testing.T) billing.Plan {
	t.Helper()
	p, ok := billing.PlanByID(billing.PlanStarter)
	require.True(t, ok)
	return p
}

// priceIn is plan's price for an anonymous payer in country who chose
// currency ("" for none), at the rates of billingtest.
func priceIn(t *testing.T, plan billing.Plan, country, currency string) billing.Price {
	t.Helper()
	got, err := billing.ChoosePayerPrice(plan, country, billing.PriceAsk{Currency: currency},
		billing.PayerReach{Market: billingtest.Markets().For(context.Background(), country, ""), Anonymous: true})
	require.NoError(t, err)
	return got.Price
}

func postingPlan(t *testing.T, id billing.PlanID) billing.Plan {
	t.Helper()
	p, ok := billing.PostingProductByID(id)
	require.True(t, ok, "%s", id)
	return p.Plan
}

// Prices at the rates of billingtest.Quotes in every country checked by hand:
// mobile money where it collects, card in US dollars everywhere.
func TestPriceOptions_ByCountry(t *testing.T) {
	t.Parallel()
	managed, ok := billing.PlanByID(billing.PlanManaged)
	require.True(t, ok)
	plans := []billing.Plan{starterPlan(t), managed, billing.ATSReportProduct(), postingPlan(t, "post_14d"), postingPlan(t, "post_30d")}
	market := billingtest.Markets()
	for country, want := range map[string][]string{
		"KE":   {"KES 1,433", "KES 12,632", "KES 912", "KES 912", "KES 1,693"},
		" ng ": {"NGN 15,324", "NGN 135,130", "NGN 9,752", "NGN 9,752", "NGN 18,110"},
		"GH":   {"GHS 131", "GHS 1,154", "GHS 83", "GHS 83", "GHS 155"},
		"ug":   {"UGX 47,770", "UGX 421,245", "UGX 30,399", "UGX 30,399", "UGX 56,455"},
		"DE":   nil, "IN": nil, "BR": nil, "JP": nil, "US": nil, "ZA": nil, "TZ": nil, "T1": nil, "XX": nil, "": nil,
	} {
		m := market.For(context.Background(), country, "")
		for i, plan := range plans {
			opts := m.PriceOptions(plan, country)
			usd := opts[len(opts)-1]
			require.Equal(t, int64(plan.USDCents), usd.AmountMinor, "%q %s", country, plan.ID)
			require.Equal(t, billing.CurrencyUSD, usd.Currency)
			require.Equal(t, []string{"card"}, usd.Methods)
			require.Empty(t, usd.Rate.RateID, "a price in dollars has no rate")
			if want == nil {
				require.Len(t, opts, 1, "%q %s: card only", country, plan.ID)
				require.Equal(t, billing.FormatPrice(usd.AmountMinor, "USD"), m.PriceToday(plan, country))
				continue
			}
			require.Len(t, opts, 2, "never more than two ways to pay")
			require.Equal(t, want[i], billing.FormatPrice(opts[0].AmountMinor, opts[0].Currency))
			require.Zero(t, opts[0].AmountMinor%100, "whole units: every operator takes them")
			require.Equal(t, []string{"mobile_money"}, opts[0].Methods)
			require.Equal(t, int64(plan.USDCents), opts[0].USDCents)
			require.Equal(t, billingtest.RateID, opts[0].Rate.RateID)
			require.Equal(t, billing.FormatPrice(usd.AmountMinor, "USD")+" ("+want[i]+" today)", m.PriceToday(plan, country))
		}
	}
}

// A currency without a usable rate, or mobile money that does not collect
// there now, leaves card in US dollars: an amount is never guessed.
func TestPriceOptions_CardOnlyWithoutRateOrMobileMoney(t *testing.T) {
	t.Parallel()
	plan, now := starterPlan(t), time.Now()
	old := []fx.Quote{{Currency: "KES", RateID: "r-old", Micros: 130_230_000, At: now.Add(-fx.MaxAge - time.Minute)}}
	for name, m := range map[string]billing.Markets{
		"zero":              {},
		"no rates":          {MobileMoney: billingtest.MobileMoney()},
		"no such currency":  {Rates: fx.Fixed(fx.NewTable(old[:0], now)), MobileMoney: billingtest.MobileMoney()},
		"stale rate":        {Rates: fx.Fixed(fx.NewTable(old, now)), MobileMoney: billingtest.MobileMoney()},
		"capability unread": {Rates: billingtest.Rates()},
		"not collecting in Kenya": {Rates: billingtest.Rates(),
			MobileMoney: billing.StaticMobileMoney{{Country: "UG", Prefix: "256", Currencies: []string{"UGX"}}}},
	} {
		market := m.For(context.Background(), "KE", "")
		opts := market.PriceOptions(plan, "KE")
		require.Len(t, opts, 1, name)
		require.Equal(t, billing.CurrencyUSD, opts[0].Currency, name)
		require.Equal(t, "US$11", market.PriceToday(plan, "KE"), name)
	}
}

// Every posting purchase is converted from its total in US dollars, so it is
// rounded once, and is within half a unit of the exact amount.
func TestPriceOptions_PostingTotalsAreRoundedOnce(t *testing.T) {
	t.Parallel()
	for _, q := range billingtest.Quotes() {
		country := map[string]string{"KES": "KE", "NGN": "NG", "GHS": "GH", "UGX": "UG"}[q.Currency]
		if country == "" {
			continue
		}
		m := billingtest.Markets().For(context.Background(), country, "")
		for _, days := range billing.Posting().PostDays() {
			for posts := 1; posts <= billing.Posting().MaxPosts; posts++ {
				p := postingPlan(t, billing.PostingProductID(days, posts))
				got := float64(m.PriceOptions(p, country)[0].AmountMinor) / 100
				exact := float64(p.USDCents) / 100 * float64(q.Micros) / 1e6
				require.InDelta(t, exact, got, 0.5, "%s %s", country, p.ID)
			}
		}
	}
}

func TestMethodsForAndLocalCurrency(t *testing.T) {
	t.Parallel()
	require.Equal(t, []string{"mobile_money"}, billing.MethodsFor("KES"))
	require.Equal(t, billing.CheckoutMethods(), billing.MethodsFor("USD"))
	require.Equal(t, billing.CheckoutMethods(), billing.MethodsFor(""))
	require.Equal(t, []string{"KES", "NGN", "GHS", "UGX"}, billing.MobileMoneyCurrencies())
	for country, want := range map[string]string{"KE": "KES", " gh": "GHS", "UG": "UGX", "NG": "NGN", "ZA": "", "DE": "", "": ""} {
		require.Equal(t, want, billing.LocalCurrency(country), country)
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
		{142900, "KES", "KES 1,429"},
		{3700000, "ugx", "UGX 37,000"},
		{33400000, "UGX", "UGX 334,000"},
		{1100, "USD", "US$11"},
		{2125, "USD", "US$21.25"},
		{250, "USD", "US$2.50"},
		{0, "KES", "KES 0"},
		{-130000, "KES", "KES -1,300"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, billing.FormatPrice(tc.minor, tc.currency))
	}
}

// plans.json keeps prices in US dollars only, and no margin.
func TestMobileMoneyPricing_PlansJSON(t *testing.T) {
	t.Parallel()
	m, err := billing.ParseMobileMoneyPricing(ui.PlansJSON)
	require.NoError(t, err)
	require.Equal(t, []string{"KE", "NG", "GH", "UG"}, m.Countries)
	require.Zero(t, m.MarginPercent)
	require.NotContains(t, string(ui.PlansJSON), "localPrices", "no local price is maintained by hand")
}

func TestParseMobileMoneyPricing_Rejects(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"unknown country": `{"mobileMoney":{"countries":["KEN"]}}`,
		"lower case":      `{"mobileMoney":{"countries":["ke"]}}`,
		"repeated":        `{"mobileMoney":{"countries":["KE","KE"]}}`,
		"dollar country":  `{"mobileMoney":{"countries":["US"]}}`,
		"negative margin": `{"mobileMoney":{"marginPercent":-1}}`,
		"mistyped margin": `{"mobileMoney":{"marginPercent":21}}`,
		"not json":        `{`,
	} {
		_, err := billing.ParseMobileMoneyPricing([]byte(raw))
		require.Error(t, err, name)
	}
	m, err := billing.ParseMobileMoneyPricing([]byte(`{}`))
	require.NoError(t, err)
	require.Empty(t, m.Countries, "no section: every country pays in US dollars")
}

func TestPayerContext(t *testing.T) {
	t.Parallel()
	require.Equal(t, billing.Payer{}, billing.PayerFromContext(context.Background()))
	ctx := billing.WithPayer(context.Background(), billing.Payer{Country: " ke", Currency: "usd", RateID: " r1 "})
	require.Equal(t, billing.Payer{Country: "KE", Currency: "USD", RateID: "r1"}, billing.PayerFromContext(ctx))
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
		{"KE starter", "KE", "", starterPlan(t), "1433.00", "KES", 143300, []string{"mobile_money"}},
		{"KE starter card in USD", "KE", "USD", starterPlan(t), "11.00", "USD", 1100, []string{"card"}},
		{"KE report", "KE", "", billing.ATSReportProduct(), "912.00", "KES", 91200, []string{"mobile_money"}},
		{"KE 14-day post", "KE", "", postingPlan(t, "post_14d"), "912.00", "KES", 91200, []string{"mobile_money"}},
		{"KE 1 job × 3 months", "KE", "", postingPlan(t, "post_90d"), "5079.00", "KES", 507900, []string{"mobile_money"}},
		{"KE 3 jobs × 1 month", "KE", "", postingPlan(t, "post_30d_x3"), "5079.00", "KES", 507900, []string{"mobile_money"}},
		{"KE 4 jobs × 14 days", "KE", "", postingPlan(t, "post_14d_x4"), "3646.00", "KES", 364600, []string{"mobile_money"}},
		{"KE 3 jobs × 1 month card in USD", "KE", "USD", postingPlan(t, "post_30d_x3"), "39.00", "USD", 3900, []string{"card"}},
		{"UG 2 jobs × 2 months", "UG", "", postingPlan(t, "post_60d_x2"), "225822.00", "UGX", 22582200, []string{"mobile_money"}},
		{"NG 3 jobs × 1 month", "NG", "", postingPlan(t, "post_30d_x3"), "54331.00", "NGN", 5433100, []string{"mobile_money"}},
		{"NG starter", "NG", "", starterPlan(t), "15324.00", "NGN", 1532400, []string{"mobile_money"}},
		{"NG report", "NG", "", billing.ATSReportProduct(), "9752.00", "NGN", 975200, []string{"mobile_money"}},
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
				CandidateID: "c1", Plan: tc.plan, Country: tc.country, Price: priceIn(t, tc.plan, tc.country, tc.currency),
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
