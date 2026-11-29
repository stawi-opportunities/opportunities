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
		{"free", "sub_1", "active", true}, // webhook race: billing activated them
		{"weird", "", "none", false},
	}
	for _, c := range cases {
		require.Equal(t, c.status, billing.DashboardStatus(c.subscription, c.subscriptionID), "%q/%q", c.subscription, c.subscriptionID)
		require.Equal(t, c.entitled, billing.Entitled(c.subscription, c.subscriptionID), "%q/%q", c.subscription, c.subscriptionID)
	}
}
