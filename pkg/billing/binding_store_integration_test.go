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

func TestSyncCatalog_RealBindingStoreIsIdempotent(t *testing.T) {
	_, db, ctx := setupStoreDB(t)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	store := billing.NewBindingStore(func(context.Context, bool) *gorm.DB { return g })
	cat := newFakeCatalog()
	plans := billing.RecurringPlans()

	first, err := billing.SyncCatalog(ctx, cat, store, plans, time.Now())
	require.NoError(t, err)
	require.True(t, first.Created)
	for range 2 {
		again, err := billing.SyncCatalog(ctx, cat, store, plans, time.Now())
		require.NoError(t, err)
		require.False(t, again.Created)
		require.Equal(t, first.CatalogVersionID, again.CatalogVersionID)
	}
	require.Len(t, cat.versions, 1)

	b, err := store.BindingFor(ctx, "starter")
	require.NoError(t, err)
	require.Equal(t, first.CatalogVersionID, b.CatalogVersionID)
	code, err := store.PlanCodeFor(ctx, b.BillingPlanID)
	require.NoError(t, err)
	require.Equal(t, "starter", code)
	_, err = store.BindingFor(ctx, "nope")
	require.ErrorIs(t, err, billing.ErrPlanNotBound)

	// A price change publishes a new version; the old plan id still maps.
	changed := append([]billing.Plan(nil), plans...)
	changed[0].USDCents = 1500
	second, err := billing.SyncCatalog(ctx, cat, store, changed, time.Now())
	require.NoError(t, err)
	require.True(t, second.Created)
	cur, err := store.CurrentBindings(ctx)
	require.NoError(t, err)
	require.Len(t, cur, len(plans))
	for _, c := range cur {
		require.Equal(t, second.CatalogVersionID, c.CatalogVersionID)
	}
	code, err = store.PlanCodeFor(ctx, b.BillingPlanID)
	require.NoError(t, err)
	require.Equal(t, "starter", code)
}

func TestStore_RefundWatchQueries(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	exec := func(q string, args ...any) {
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO candidate_checkouts (prompt_id, candidate_id, plan_id, status, paid_at, activated_at, kind, billing_subscription_id)
	      VALUES ('sess_1','c','starter','paid', now(), now(), 'subscription', 'sub_1'),
	             ('chk_ats','c','ats_report','paid', now(), now(), '', ''),
	             ('chk_old','c','starter','paid', now() - interval '60 days', now() - interval '60 days', '', ''),
	             ('chk_unactivated','c','starter','paid', now(), NULL, '', '')`)
	rows, err := s.ListRefundWatch(ctx, time.Now().Add(-billing.RefundWatch), 10)
	require.NoError(t, err)
	require.Len(t, rows, 1, "seeker plans only, activated, within the window")
	require.Equal(t, "sess_1", rows[0].PromptID)
	require.True(t, rows[0].IsSubscription())
	require.Equal(t, "sub_1", rows[0].BillingSubscriptionID)

	require.NoError(t, s.RecordRefundCheck(ctx, "sess_1", "partial", "2.00"))
	got, err := s.GetByPromptID(ctx, "sess_1")
	require.NoError(t, err)
	require.Equal(t, "partial", got.RefundState)

	exec(`UPDATE candidate_checkouts SET refund_state='full', refund_applied_at=now() WHERE prompt_id='sess_1'`)
	require.NoError(t, s.RecordRefundCheck(ctx, "sess_1", "partial", "1.00"))
	got, err = s.GetByPromptID(ctx, "sess_1")
	require.NoError(t, err)
	require.Equal(t, "full", got.RefundState, "full is never downgraded")

	pending, err := s.ListRefundCancelPending(ctx, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, s.MarkRefundCancelled(ctx, "sess_1"))
	pending, err = s.ListRefundCancelPending(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, pending)
}
