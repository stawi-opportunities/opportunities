package billing_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/ui"
)

// publicProduct is one product as ui/data/plans.json shows it.
type publicProduct struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Price    int      `json:"price"`
	USDCents int      `json:"usdCents"`
	Interval string   `json:"interval"`
	Features []string `json:"features"`
}

// The public pages (pricing cards, Product JSON-LD, FAQ) read their prices
// from ui/data/plans.json; checkout charges pkg/billing's catalog. A price
// shown to the visitor must be the price charged.
func TestPlansJSON_MatchesCatalog(t *testing.T) {
	t.Parallel()
	var doc struct {
		Currency       string          `json:"currency"`
		PaymentMethods []string        `json:"paymentMethods"`
		Plans          []publicProduct `json:"plans"`
		ATSReport      publicProduct   `json:"atsReport"`
	}
	require.NoError(t, json.Unmarshal(ui.PlansJSON, &doc))
	require.Equal(t, "USD", doc.Currency)
	require.Equal(t, billing.CheckoutMethods(), doc.PaymentMethods,
		"the pages name the payment methods checkout offers")

	offered := billing.OfferedPlans()
	require.Len(t, doc.Plans, len(offered), "plans.json lists exactly the plans on sale")

	check := func(t *testing.T, got publicProduct, want billing.Plan) {
		t.Helper()
		require.Equal(t, string(want.ID), got.ID)
		require.Equal(t, want.Name, got.Name, "%s: name", want.ID)
		require.Equal(t, want.Amount, got.Price, "%s: price", want.ID)
		require.Equal(t, want.USDCents, got.USDCents, "%s: usd cents", want.ID)
		require.Equal(t, want.Currency, doc.Currency, "%s: currency", want.ID)
		require.Equal(t, want.Interval, got.Interval, "%s: interval", want.ID)
		require.NotEmpty(t, got.Features, "%s: features", want.ID)
	}
	for i, want := range offered {
		t.Run(string(want.ID), func(t *testing.T) { check(t, doc.Plans[i], want) })
	}
	t.Run("ats_report", func(t *testing.T) {
		want := billing.ATSReportProduct()
		got := doc.ATSReport
		require.Equal(t, string(want.ID), got.ID)
		require.Equal(t, want.Amount, got.Price)
		require.Equal(t, want.USDCents, got.USDCents)
		require.Equal(t, want.Interval, got.Interval)
	})
}

// The subscriptions on sale are exactly Starter and Managed (owner,
// 2026-12-19), each a real, chargeable monthly plan.
func TestOfferedPlans_AreSellable(t *testing.T) {
	t.Parallel()
	offered := billing.OfferedPlans()
	require.NotEmpty(t, offered)
	ids := make([]billing.PlanID, 0, len(offered))
	for _, p := range offered {
		_, ok := billing.PlanByID(p.ID)
		require.True(t, ok, "%s is in the catalog", p.ID)
		ids = append(ids, p.ID)
	}
	require.Equal(t, []billing.PlanID{billing.PlanStarter, billing.PlanManaged}, ids)
}

// The owner's price list (2026-12-19). The pages, the catalog and the
// checkout all read ui/data/plans.json; changing a price is a decision, so
// it changes here too.
func TestPriceList_OwnerPrices(t *testing.T) {
	t.Parallel()
	for id, want := range map[billing.PlanID]int{
		"starter": 1100, "managed": 9700, "ats_report": 700, "post_14d": 700, "post_30d": 1300,
		"post_90d": 3900, "post_30d_x3": 3900,
	} {
		p, ok := billing.ProductByID(id)
		require.True(t, ok, "%s is on sale", id)
		require.Equal(t, want, p.USDCents, "%s", id)
		require.Equal(t, want/100, p.Amount, "%s: major units", id)
	}
}

// A buyer is never shown more than two options at a time, and every option
// can be bought. The subscriptions are exactly the plans on sale; the CV
// report is sold in its own context, never among them.
func TestOffers_AtMostTwoOfEach(t *testing.T) {
	t.Parallel()
	subscriptions, employers := billing.Offers()
	require.LessOrEqual(t, len(subscriptions), billing.MaxChoices, "subscriptions: at most %d at a time", billing.MaxChoices)
	require.LessOrEqual(t, len(employers), billing.MaxChoices, "employers: at most %d at a time", billing.MaxChoices)

	var onSale []billing.PlanID
	for _, p := range billing.OfferedPlans() {
		require.True(t, p.Recurring(), "%s is a subscription", p.ID)
		onSale = append(onSale, p.ID)
	}
	require.Equal(t, onSale, subscriptions, "the subscriptions shown are the plans on sale")

	// Every priced posting unit is one of the employer options.
	require.Len(t, employers, len(billing.Posting().Durations))
	for _, d := range billing.Posting().Durations {
		require.Contains(t, employers, billing.PostingProductID(d.Days, 1))
	}
}
