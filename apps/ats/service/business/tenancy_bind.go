package business

import (
	"context"
	"fmt"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// partitionTenancy is a partition as util.TenancyInfo.
type partitionTenancy struct{ tenant, partition string }

func (t partitionTenancy) GetTenantID() string    { return t.tenant }
func (t partitionTenancy) GetPartitionID() string { return t.partition }
func (t partitionTenancy) GetAccessID() string    { return "" }

// BindPartition returns ctx acting in one partition as the same profile:
// the security claims, Frame's tenancy (RLS) claims and the context
// tenancy (what peer clients send as X-Tenant-Id/X-Partition-Id) all name
// it. Callers bind only a partition they have authorised the caller for:
// a workspace they are a member of, or the partition of their own
// application.
func BindPartition(ctx context.Context, tenantID, partitionID string) (context.Context, error) {
	c := security.ClaimsFromContext(ctx)
	if c == nil {
		return ctx, fmt.Errorf("%w: missing claims", models.ErrForbidden)
	}
	if tenantID == "" || partitionID == "" {
		return ctx, fmt.Errorf("%w: no partition to bind", models.ErrForbidden)
	}
	bound := *c
	bound.TenantID, bound.PartitionID, bound.AccessID = tenantID, partitionID, ""
	if len(c.Ext) > 0 {
		bound.Ext = make(map[string]any, len(c.Ext))
		for k, v := range c.Ext {
			if k != "partition_ids" {
				bound.Ext[k] = v
			}
		}
	}
	ctx = bound.ClaimsToContext(ctx)
	// An internal caller's claims read the context tenancy (its secondary
	// claims): make that the same partition, so nothing can override it.
	ctx = util.SetTenancy(ctx, partitionTenancy{tenant: tenantID, partition: partitionID})
	return tenancy.WithClaims(ctx, &tenancy.Claims{TenantID: tenantID, PartitionIDs: []string{partitionID}}), nil
}
