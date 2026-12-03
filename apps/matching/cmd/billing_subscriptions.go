package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/services"
)

// newConnectBilling dials service-billing for the seeker subscriptions.
// nil, nil when BILLING_SUBSCRIPTIONS_URI is unset (one-month passes).
func newConnectBilling(ctx context.Context, cfg *candidatesconfig.CandidatesConfig) (*billing.ConnectBilling, error) {
	uri := strings.TrimSpace(cfg.BillingSubscriptionsURI)
	if uri == "" {
		return nil, nil
	}
	tenantID, partitionID := cfg.BillingPartition()
	partition := billing.Partition{TenantID: tenantID, PartitionID: partitionID}
	if err := partition.Validate(); err != nil {
		return nil, fmt.Errorf("BILLING_TENANT_ID and BILLING_PARTITION_ID (or the notification sender partition) "+
			"are required with BILLING_SUBSCRIPTIONS_URI: %w", err)
	}
	clients, err := services.NewBillingSubscriptionClients(ctx, cfg, uri)
	if err != nil {
		return nil, err
	}
	return billing.NewConnectBilling(clients.Collection, clients.Billing, partition)
}

// syncBillingCatalog is the setup Job's billing catalog step: it publishes
// the monthly seeker plans to service-billing, one catalog per charge
// currency, and records their ids
// (billing_plan_bindings). Skipped when subscriptions are not configured.
func syncBillingCatalog(ctx context.Context, cfg *candidatesconfig.CandidatesConfig, db func(context.Context, bool) *gorm.DB) error {
	cb, err := newConnectBilling(ctx, cfg)
	if err != nil {
		return fmt.Errorf("billing catalog sync: %w", err)
	}
	if cb == nil {
		util.Log(ctx).Info("billing catalog sync: BILLING_SUBSCRIPTIONS_URI unset; skipped")
		return nil
	}
	results, err := billing.SyncCatalogs(ctx, cb.Catalog(), billing.NewBindingStore(db), billing.RecurringPlans(), time.Now().UTC())
	if err != nil {
		return fmt.Errorf("billing catalog sync: %w", err)
	}
	for _, res := range results {
		util.Log(ctx).WithField("currency", res.Currency).WithField("catalog_version_id", res.CatalogVersionID).
			WithField("created", res.Created).Info("billing catalog sync: seeker plans published")
	}
	return nil
}

// billingPartition is the Stawi CV partition payments are taken in: hosted
// checkout sessions are opened there, like billing's subscriptions.
func billingPartition(cfg *candidatesconfig.CandidatesConfig) billing.Partition {
	tenantID, partitionID := cfg.BillingPartition()
	return billing.Partition{TenantID: tenantID, PartitionID: partitionID}
}
