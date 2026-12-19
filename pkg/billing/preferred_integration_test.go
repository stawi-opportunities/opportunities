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

// A subscription keeps the currency and the price it started at. A Kenyan
// seeker subscribed in shillings on an earlier release's catalog: after
// that catalog stops being sold, after the rate moves, and whatever the
// renewal event's currency says, their renewal costs what they were promised.
func TestExistingLocalSubscription_RenewsAtItsPrice(t *testing.T) {
	store, db, ctx := setupStoreDB(t)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	bindings := billing.NewBindingStore(func(context.Context, bool) *gorm.DB { return g })
	require.NoError(t, bindings.ReplaceCurrent(ctx, "KES", []billing.PlanBinding{{BillingPlanID: "bp_kes", PlanCode: "starter",
		CatalogID: "stawi-cv-seekers-kes", CatalogVersionID: "cv_kes", SpecHash: "x", AmountCents: 142900, Currency: "KES"}}))
	_, err = billing.SyncCatalog(ctx, newFakeCatalog(), bindings, billing.RecurringPlans(), nil, time.Now())
	require.NoError(t, err)
	require.NotEqual(t, int64(142900), priceIn(t, starterPlan(t), "KE", "").AmountMinor, "today's amount is another one")

	f := newLifecycleFixture()
	f.h.Plans = bindings
	f.h.Ledger = store
	e := event(t, billing.LifecycleEvent{Event: billing.LifecyclePaymentFailed, InvoiceID: "inv_renew", PlanID: "bp_kes",
		Currency: "USD", Data: map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}})
	require.NoError(t, f.h.Handle(ctx, nil, e))

	require.Len(t, f.coll.collects, 1)
	require.Equal(t, []string{"mobile_money"}, f.coll.collects[0].Methods, "renewal pay page in KES methods")
	row, err := store.GetByPromptID(ctx, "sess_renew1")
	require.NoError(t, err)
	require.Equal(t, "KES", row.Currency)
	require.Equal(t, int64(142900), row.AmountCents)
}
