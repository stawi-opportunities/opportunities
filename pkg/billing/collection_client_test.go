package billing_test

import (
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEntitlementStatus(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "paid", billing.EntitlementStatus(billing.LifecycleBilled))
	assert.Equal(t, "past_due", billing.EntitlementStatus(billing.LifecyclePastDue))
	assert.Equal(t, "cancelled", billing.EntitlementStatus(billing.LifecycleCancelled))
	assert.Equal(t, "", billing.EntitlementStatus("unknown"))
}

func TestValidateStartSubscriptionInput(t *testing.T) {
	t.Parallel()
	err := billing.ValidateStartSubscriptionInput(billing.StartSubscriptionRequest{})
	require.Error(t, err)
	err = billing.ValidateStartSubscriptionInput(billing.StartSubscriptionRequest{
		ProfileID: "p", PlanID: "pro", CatalogVersionID: "cv", Currency: "USD",
	})
	require.NoError(t, err)
}
