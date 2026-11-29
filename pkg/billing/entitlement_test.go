package billing_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

func TestDashboardStatusAndEntitled(t *testing.T) {
	cases := []struct {
		subscription, subscriptionID string
		status                       string
		entitled                     bool
	}{
		{"paid", "", "active", true},
		{"PAID ", "sub_1", "active", true},
		{"trial", "", "active", true},
		{"active", "", "active", true}, // legacy rows
		{"past_due", "sub_1", "past_due", true},
		{"cancelled", "sub_1", "cancelled", false},
		{"canceled", "", "cancelled", false},
		{"free", "", "none", false},
		{"", "", "none", false},
		{"free", "sub_1", "none", false}, // lapsed: demoted to free, the subscription id is history
		{"weird", "", "none", false},
		{"cancelled", "", "cancelled", false},
	}
	for _, c := range cases {
		_ = c.subscriptionID // the id never decides
		require.Equal(t, c.status, billing.DashboardStatus(c.subscription), "%q/%q", c.subscription, c.subscriptionID)
		require.Equal(t, c.entitled, billing.Entitled(c.subscription), "%q/%q", c.subscription, c.subscriptionID)
	}
}

// EntitledTiers is exactly the set of stored values Entitled accepts.
func TestEntitledTiers(t *testing.T) {
	for _, v := range billing.EntitledTiers() {
		require.True(t, billing.Entitled(v), v)
	}
	for _, v := range []string{"free", "cancelled", "canceled", "", "x"} {
		require.NotContains(t, billing.EntitledTiers(), v)
		require.False(t, billing.Entitled(v), v)
	}
}
