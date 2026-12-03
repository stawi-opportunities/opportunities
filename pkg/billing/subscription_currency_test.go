package billing_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

func currencyBindings() *memBindings {
	return &memBindings{rows: []billing.PlanBinding{
		{BillingPlanID: "bp_usd", PlanCode: "starter", CatalogVersionID: "cv_usd", Currency: "USD", AmountCents: 1000, Current: true},
		{BillingPlanID: "bp_kes", PlanCode: "starter", CatalogVersionID: "cv_kes", Currency: "KES", AmountCents: 130000, Current: true},
		{BillingPlanID: "bp_kes_old", PlanCode: "starter", CatalogVersionID: "cv_kes_0", Currency: "KES", AmountCents: 120000},
	}}
}

// A Kenyan seeker subscribes in KES on the KES catalog (mobile money); the
// same seeker choosing card in USD subscribes on the USD catalog, card only.
// The subscription renews in the currency it started in (its catalog
// version's).
func TestSubscriptionCheckout_StartsInThePayersCurrency(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, country, currency string
		wantPlan, wantVersion   string
		wantCurrency            string
		wantMinor               int64
		wantMethods             []string
	}{
		{"Kenya local", "KE", "", "bp_kes", "cv_kes", "KES", 130000, []string{"mobile_money"}},
		{"Kenya card in USD", "KE", "USD", "bp_usd", "cv_usd", "USD", 1000, []string{"card"}},
		{"elsewhere", "FR", "", "bp_usd", "cv_usd", "USD", 1000, []string{"card"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			coll := &fakeCollection{startRes: billing.StartSubscriptionResult{
				PageURL: "https://pay.test/c/s", SessionRef: "sess_1", InvoiceID: "inv_1", SubscriptionID: "sub_1"}}
			sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://stawicv.test")
			res, err := sc.Start(context.Background(), billing.CheckoutRequest{
				CandidateID: "cand_1", Plan: starterPlan(t), Country: tc.country, Currency: tc.currency,
			})
			require.NoError(t, err)
			require.Len(t, coll.starts, 1)
			in := coll.starts[0]
			require.Equal(t, tc.wantPlan, in.PlanID)
			require.Equal(t, tc.wantVersion, in.CatalogVersionID)
			require.Equal(t, tc.wantCurrency, in.Currency)
			require.Equal(t, tc.wantMethods, in.Methods)
			require.Equal(t, tc.country, in.Metadata["country"])
			require.Equal(t, tc.wantMinor, res.AmountMinor)
			require.Equal(t, tc.wantCurrency, res.Currency)
		})
	}

	sc := billing.NewSubscriptionCheckout(&fakeCollection{}, currencyBindings(), "https://x")
	_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: starterPlan(t), Country: "NG", Currency: "USD"})
	require.ErrorIs(t, err, billing.ErrCurrencyNotOffered)
	_, err = sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: starterPlan(t), Country: "NG"})
	require.ErrorIs(t, err, billing.ErrPlanNotBound, "NGN not published yet")
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
}

// An open checkout is offered again only in the currency asked for: a
// seeker who switches to card in USD gets a USD checkout.
func TestSubscriptionCheckout_ReusesOpenCheckoutOfTheSameCurrency(t *testing.T) {
	t.Parallel()
	open := billing.Checkout{PromptID: "sess_open", CandidateID: "cand_1", PlanID: "starter", Kind: billing.KindSubscription,
		Currency: "KES", AmountCents: 130000, RedirectURL: "https://pay.test/c/open", BillingSubscriptionID: "sub_open"}
	coll := &fakeCollection{startRes: billing.StartSubscriptionResult{PageURL: "https://pay.test/c/new", SessionRef: "sess_new", SubscriptionID: "sub_new"}}
	sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(&fakePending{row: open, found: true})

	res, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE"})
	require.NoError(t, err)
	require.Equal(t, "sess_open", res.PromptID)
	require.Equal(t, "KES", res.Currency)
	require.Equal(t, int64(130000), res.AmountMinor)
	require.Empty(t, coll.starts)

	res, err = sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
	require.NoError(t, err)
	require.Equal(t, "sess_new", res.PromptID)
	require.Len(t, coll.starts, 1)
	require.Equal(t, "USD", coll.starts[0].Currency)
}

type memRenewalLedger struct{ rows []billing.Checkout }

func (l *memRenewalLedger) Create(_ context.Context, c billing.Checkout) error {
	l.rows = append(l.rows, c)
	return nil
}

// A KES subscriber's renewal pay link offers KES methods and its ledger row
// records the price of the plan they are on (the catalog version they
// started on, even after a price change).
func TestLifecycle_RenewalKeepsTheSubscriptionsCurrency(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	f.h.Plans = currencyBindings()
	ledger := &memRenewalLedger{}
	f.h.Ledger = ledger
	e := event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_r", PlanID: "bp_kes_old",
		Currency: "kes", Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})
	require.NoError(t, f.h.Handle(context.Background(), nil, e))

	require.Len(t, f.coll.collects, 1)
	require.Equal(t, []string{"mobile_money"}, f.coll.collects[0].Methods)
	require.Len(t, ledger.rows, 1)
	require.Equal(t, "KES", ledger.rows[0].Currency)
	require.Equal(t, int64(120000), ledger.rows[0].AmountCents, "the subscriber's own (older) price")
	require.Equal(t, "starter", ledger.rows[0].PlanID)
}
