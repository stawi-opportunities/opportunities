package billing_test

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

func currencyBindings() *memBindings {
	return &memBindings{rows: []billing.PlanBinding{
		{BillingPlanID: "bp_usd", PlanCode: "starter", CatalogVersionID: "cv_usd", Currency: "USD", AmountCents: 1000, Current: true},
		{BillingPlanID: "bp_kes", PlanCode: "starter", CatalogVersionID: "cv_kes", Currency: "KES", AmountCents: 130000, Current: true},
		{BillingPlanID: "bp_kes_old", PlanCode: "starter", CatalogVersionID: "cv_kes_0", Currency: "KES", AmountCents: 120000},
		{BillingPlanID: "bp_ngn", PlanCode: "starter", CatalogVersionID: "cv_ngn", Currency: "NGN", AmountCents: 1500000, Current: true},
	}}
}

// A Kenyan seeker subscribes in KES on the KES catalog (mobile money); the
// same seeker choosing card in USD subscribes on the USD catalog, card only.
// A Nigerian seeker subscribes in NGN by mobile money (where pawaPay's
// capability offers it), or by card in USD.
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
		{"Nigeria local", "NG", "", "bp_ngn", "cv_ngn", "NGN", 1500000, []string{"mobile_money"}},
		{"Nigeria card in USD", "NG", "USD", "bp_usd", "cv_usd", "USD", 1000, []string{"card"}},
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
	_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: starterPlan(t), Country: "NG", Currency: "KES"})
	require.ErrorIs(t, err, billing.ErrCurrencyNotOffered)
	_, err = sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "c", Plan: starterPlan(t), Country: "GH"})
	require.ErrorIs(t, err, billing.ErrPlanNotBound, "GHS not published yet")
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
}

// An open checkout is offered again only in the currency asked for. A
// seeker who switches currency gets a new checkout, and the open one is
// closed (its pending billing subscription cancelled, its ledger row
// failed), so at most one subscription checkout is open; an open one that
// is already paid is left to be confirmed and no second one is started.
func TestSubscriptionCheckout_CurrencySwitch(t *testing.T) {
	t.Parallel()
	open := billing.Checkout{PromptID: "sess_open", CandidateID: "cand_1", PlanID: "starter", Kind: billing.KindSubscription,
		Currency: "KES", AmountCents: 130000, RedirectURL: "https://pay.test/c/open", BillingSubscriptionID: "sub_open"}
	newColl := func() *fakeCollection {
		return &fakeCollection{startRes: billing.StartSubscriptionResult{PageURL: "https://pay.test/c/new", SessionRef: "sess_new", SubscriptionID: "sub_new"}}
	}

	t.Run("same currency reuses", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		res, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE"})
		require.NoError(t, err)
		require.Equal(t, "sess_open", res.PromptID)
		require.Equal(t, "KES", res.Currency)
		require.Equal(t, int64(130000), res.AmountMinor)
		require.Empty(t, coll.starts)
		require.Empty(t, coll.cancels)
		require.Empty(t, pending.resolved)
	})
	t.Run("other currency replaces", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionID: "sub_open", SubscriptionState: "PENDING", InvoiceState: "ISSUED"}
		coll.cancelState = "CANCELLED"
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		res, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.NoError(t, err)
		require.Equal(t, "sess_new", res.PromptID)
		require.Equal(t, []string{"sess_open"}, coll.confirms, "checked before closing")
		require.Equal(t, []string{"sub_open"}, coll.cancels)
		require.Equal(t, []string{"sess_open:failed"}, pending.resolved)
		require.Len(t, coll.starts, 1)
		require.Equal(t, "USD", coll.starts[0].Currency)
	})
	t.Run("unpaid open checkout that billing reports not completed is replaced", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirmErr = fmt.Errorf("billing: confirm payment sess_open: %w",
			connect.NewError(connect.CodeFailedPrecondition, "checkout session is not completed"))
		coll.cancelState = "CANCELLED"
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		res, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.NoError(t, err)
		require.Equal(t, "sess_new", res.PromptID)
		require.Equal(t, []string{"sess_open"}, coll.confirms)
		require.Equal(t, []string{"sub_open"}, coll.cancels, "its pending subscription is cancelled")
		require.Equal(t, []string{"sess_open:failed"}, pending.resolved)
		require.Len(t, coll.starts, 1)
		require.Equal(t, "USD", coll.starts[0].Currency)
	})
	t.Run("other confirm errors still refuse the switch", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirmErr = connect.NewError(connect.CodeUnavailable, "billing down")
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.Error(t, err)
		require.Empty(t, coll.cancels)
		require.Empty(t, pending.resolved)
		require.Empty(t, coll.starts)
	})
	t.Run("paid open checkout blocks", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionID: "sub_open", Paid: true}
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.ErrorIs(t, err, billing.ErrPaymentInProgress)
		require.Empty(t, coll.cancels)
		require.Empty(t, coll.starts)
		require.Empty(t, pending.resolved)
	})
	t.Run("active subscription is not cancelled", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionID: "sub_open", SubscriptionState: "SUBSCRIPTION_STATE_ACTIVE"}
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.ErrorIs(t, err, billing.ErrPaymentInProgress)
		require.Empty(t, coll.cancels, "an active (renewing) subscription is never cancelled here")
		require.Empty(t, coll.starts)
	})
	t.Run("paid between check and cancel", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionID: "sub_open", SubscriptionState: "PENDING"}
		coll.cancelState = "ACTIVE" // billing only marked it to end at period end
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.ErrorIs(t, err, billing.ErrPaymentInProgress)
		require.Empty(t, pending.resolved, "the paid row is not failed")
		require.Empty(t, coll.starts)
	})
	t.Run("payment in flight refuses the switch", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionID: "sub_open", SubscriptionState: "PENDING"}
		coll.cancelErr = connect.NewError(connect.CodeFailedPrecondition, "invoice payment in flight")
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.ErrorIs(t, err, billing.ErrPaymentInProgress)
		require.Empty(t, pending.resolved)
		require.Empty(t, coll.starts)
	})
	t.Run("not completed and payment in flight refuses the switch", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirmErr = connect.NewError(connect.CodeFailedPrecondition, "checkout session is not completed")
		coll.cancelErr = connect.NewError(connect.CodeFailedPrecondition, "invoice payment in flight")
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.ErrorIs(t, err, billing.ErrPaymentInProgress)
		require.Equal(t, []string{"sub_open"}, coll.cancels)
		require.Empty(t, pending.resolved)
		require.Empty(t, coll.starts)
	})
	t.Run("subscription gone counts as done", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionID: "sub_open", SubscriptionState: "PENDING"}
		coll.cancelErr = connect.NewError(connect.CodeNotFound, "no such subscription")
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		res, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.NoError(t, err)
		require.Equal(t, "sess_new", res.PromptID)
		require.Equal(t, []string{"sess_open:failed"}, pending.resolved)
	})
	t.Run("row paid meanwhile", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true, resolveTo: billing.StatusPaid}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionID: "sub_open", SubscriptionState: "PENDING"}
		coll.cancelState = "CANCELLED"
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.ErrorIs(t, err, billing.ErrPaymentInProgress)
		require.Empty(t, coll.starts)
	})
	t.Run("cancel failure starts nothing", func(t *testing.T) {
		t.Parallel()
		coll, pending := newColl(), &fakePending{row: open, found: true}
		coll.confirm = billing.ConfirmPaymentResult{SubscriptionState: "PENDING"}
		coll.cancelErr = errors.New("billing down")
		sc := billing.NewSubscriptionCheckout(coll, currencyBindings(), "https://x").WithPending(pending)
		_, err := sc.Start(context.Background(), billing.CheckoutRequest{CandidateID: "cand_1", Plan: starterPlan(t), Country: "KE", Currency: "USD"})
		require.Error(t, err)
		require.Empty(t, coll.starts, "never two open subscription checkouts")
		require.Empty(t, pending.resolved)
	})
}

type memRenewalLedger struct{ rows []billing.Checkout }

func (l *memRenewalLedger) Create(_ context.Context, c billing.Checkout) error {
	l.rows = append(l.rows, c)
	return nil
}

// A KES subscriber's renewal pay link offers KES methods and its ledger row
// records the price of the plan they are on (the catalog version they
// started on, even after a price change). The subscription's binding wins
// over the event's currency, which may be empty or wrong; without a
// binding the event's currency is used, then USD.
func TestLifecycle_RenewalKeepsTheSubscriptionsCurrency(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, billingPlan, eventCurrency string
		wantCurrency                     string
		wantMinor                        int64
		wantMethods                      []string
	}{
		{"binding, event KES", "bp_kes_old", "kes", "KES", 120000, []string{"mobile_money"}},
		{"binding, event currency empty", "bp_kes_old", "", "KES", 120000, []string{"mobile_money"}},
		{"binding wins over event", "bp_kes", "USD", "KES", 130000, []string{"mobile_money"}},
		{"no binding, event currency", "bp_unknown", "KES", "KES", 130000, []string{"mobile_money"}},
		{"no binding, no currency", "bp_unknown", "", "USD", 1000, []string{"card"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLifecycleFixture()
			binds := currencyBindings()
			binds.rows = append(binds.rows, billing.PlanBinding{BillingPlanID: "bp_unknown", PlanCode: "starter"})
			f.h.Plans = binds
			ledger := &memRenewalLedger{}
			f.h.Ledger = ledger
			e := event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_r", PlanID: tc.billingPlan,
				Currency: tc.eventCurrency, Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})
			require.NoError(t, f.h.Handle(context.Background(), nil, e))

			require.Len(t, f.coll.collects, 1)
			require.Equal(t, tc.wantMethods, f.coll.collects[0].Methods)
			require.Len(t, ledger.rows, 1)
			require.Equal(t, tc.wantCurrency, ledger.rows[0].Currency)
			require.Equal(t, tc.wantMinor, ledger.rows[0].AmountCents)
			require.Equal(t, "starter", ledger.rows[0].PlanID)
		})
	}
}

// A binding lookup failure is retried (the event is redelivered), never
// priced in a guessed currency.
func TestLifecycle_RenewalBindingErrorIsRetried(t *testing.T) {
	t.Parallel()
	f := newLifecycleFixture()
	binds := currencyBindings()
	binds.bindingErr = errors.New("db blip")
	f.h.Plans = binds
	e := event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_r", PlanID: "bp_kes",
		Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})
	require.Error(t, f.h.Handle(context.Background(), nil, e))
	require.Empty(t, f.coll.collects)
	binds.bindingErr = nil
	require.NoError(t, f.h.Handle(context.Background(), nil, e), "the redelivery sends the reminder")
	require.Len(t, f.coll.collects, 1)
	require.Equal(t, []string{"mobile_money"}, f.coll.collects[0].Methods)
}
