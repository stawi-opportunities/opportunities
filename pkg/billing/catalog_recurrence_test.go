package billing_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

func TestCatalog_SeekerPlansRenewMonthly(t *testing.T) {
	t.Parallel()
	plans := billing.Catalog()
	require.NotEmpty(t, plans)
	for _, p := range plans {
		require.Equal(t, billing.RecurrenceMonthly, p.Recurrence, "seeker plan %s must be a monthly subscription", p.ID)
		require.True(t, p.Recurring(), "seeker plan %s", p.ID)
		require.Equal(t, "month", p.Interval, "seeker plan %s", p.ID)
	}
	require.Equal(t, plans, billing.RecurringPlans(), "every seeker plan is synced to the billing catalog")
}

func TestCatalog_OneTimeProductsNeverRenew(t *testing.T) {
	t.Parallel()
	products := billing.OneTimeProducts()
	require.NotEmpty(t, products)
	for _, p := range products {
		require.False(t, p.Recurring(), "one-time product %s must not renew", p.ID)
		require.Contains(t, []billing.Recurrence{billing.RecurrenceOneTime, ""}, p.Recurrence, "product %s", p.ID)
		require.True(t, billing.IsOneTimeProduct(p.ID), "product %s", p.ID)
		_, sellable := billing.PlanByID(p.ID)
		require.False(t, sellable, "one-time product %s is not a seeker plan", p.ID)
	}
	ats := billing.ATSReportProduct()
	require.Equal(t, billing.RecurrenceOneTime, ats.Recurrence)
}

func TestRecurringPlans_ExcludesOneTime(t *testing.T) {
	t.Parallel()
	for _, p := range billing.RecurringPlans() {
		require.False(t, billing.IsOneTimeProduct(p.ID), "plan %s", p.ID)
	}
}
