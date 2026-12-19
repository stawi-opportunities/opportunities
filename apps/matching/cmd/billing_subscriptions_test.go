package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
)

// The setup Job must not publish plans no card can pay for: with billing
// configured, each plan on sale needs its product. The refusal comes before
// billing is dialled, so nothing can have been published.
func TestSyncBillingCatalog_NeedsCardProducts(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ products, want string }{
		"missing":        {"", "no card product for starter:USD, managed:USD"},
		"one plan short": {"starter:USD=dodo/pdt_1", "no card product for managed:USD"},
		"malformed":      {"starter:USD=pdt_1", "want plan:CURRENCY=provider/product"},
		// Accepted: the next step (the partition, unset here) is reached.
		"complete": {"starter:USD=dodo/pdt_1,managed:USD=dodo/pdt_2", "BILLING_PARTITION_ID"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := &candidatesconfig.CandidatesConfig{BillingSubscriptionsURI: "http://billing.test", BillingPlanProducts: tc.products}
			err := syncBillingCatalog(context.Background(), cfg, nil)
			require.ErrorContains(t, err, tc.want)
			if name != "complete" {
				require.ErrorContains(t, err, "BILLING_PLAN_PRODUCTS")
			}
		})
	}
}

// Local and test runs have no billing: nothing to publish, no product needed.
func TestSyncBillingCatalog_SkippedWithoutBilling(t *testing.T) {
	t.Parallel()
	require.NoError(t, syncBillingCatalog(context.Background(), &candidatesconfig.CandidatesConfig{}, nil))
}
