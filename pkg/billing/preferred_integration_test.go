//go:build integration

package billing_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// A subscription keeps the currency it started in. A Kenyan seeker who
// preferred KES subscribes in KES; they then prefer USD. Their next new
// checkout would default to USD, but the renewal of the KES subscription
// is priced from its plan binding in Postgres (KES), whatever the
// preference or the renewal event's currency says. Renewals never read
// the preference.
func TestPreferredCurrency_NeverChangesASubscriptionsCurrency(t *testing.T) {
	store, db, ctx := setupStoreDB(t)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	bindings := billing.NewBindingStore(func(context.Context, bool) *gorm.DB { return g })
	_, err = billing.SyncCatalogs(ctx, newFakeCatalog(), bindings, billing.RecurringPlans(), nil, time.Now())
	require.NoError(t, err)
	plan := starterPlan(t)

	// Subscribe while preferring KES (no currency named at checkout).
	choice, err := billing.ChoosePrice(plan, "KE", "", "KES")
	require.NoError(t, err)
	require.Equal(t, "KES", choice.Currency)
	coll := &fakeCollection{startRes: billing.StartSubscriptionResult{
		PageURL: "https://pay.test/c/s", SessionRef: "sess_start", InvoiceID: "inv_1", SubscriptionID: "sub_1"}}
	sc := billing.NewSubscriptionCheckout(coll, bindings, "https://stawicv.test")
	res, err := sc.Start(ctx, billing.CheckoutRequest{CandidateID: "cand_1", Plan: plan, Country: "KE", Currency: choice.Currency})
	require.NoError(t, err)
	require.Equal(t, "KES", res.Currency)
	require.Len(t, coll.starts, 1)
	kesPlan := coll.starts[0].PlanID
	require.NotEmpty(t, kesPlan)

	// The seeker now prefers USD: a new checkout would default to it.
	next, err := billing.ChoosePrice(plan, "KE", "", "USD")
	require.NoError(t, err)
	require.Equal(t, "USD", next.Currency)

	// The KES subscription renews (an event that even claims USD).
	f := newLifecycleFixture()
	f.h.Plans = bindings
	f.h.Ledger = store
	e := event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_renew", PlanID: kesPlan,
		Currency: "USD", Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})
	require.NoError(t, f.h.Handle(ctx, nil, e))

	require.Len(t, f.coll.collects, 1)
	require.Equal(t, []string{"mobile_money"}, f.coll.collects[0].Methods, "renewal pay page in KES methods")
	row, err := store.GetByPromptID(ctx, "sess_renew1")
	require.NoError(t, err)
	require.Equal(t, "KES", row.Currency, "the renewal keeps the subscription's currency")
	require.Equal(t, int64(142900), row.AmountCents)
}
