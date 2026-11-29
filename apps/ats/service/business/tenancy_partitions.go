package business

import (
	"context"
	"fmt"

	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// TenancyPartitions creates workspace partitions with tenancy's
// CreatePartition, as the ATS service account. Each workspace partition is
// parentless in the Stawi CV tenant: a child of the Stawi CV partition
// would inherit its tenancy_access membership (every Stawi CV user), so
// Keto would count every user a member of every workspace. The tenant is
// fixed by config, never taken from a request, and the created partition
// is checked to be that tenant's and parentless. allow_auto_access is off:
// nobody gains access to a workspace partition by signing in.
type TenancyPartitions struct {
	Client   tenancyv1connect.TenancyServiceClient
	TenantID string
}

func (t TenancyPartitions) CreateWorkspacePartition(ctx context.Context, name, ownerProfileID string) (string, string, error) {
	if t.Client == nil || t.TenantID == "" {
		return "", "", fmt.Errorf("%w: tenancy client and tenant required", models.ErrUnavailable)
	}
	props, err := structpb.NewStruct(map[string]any{
		"kind":              "hire_workspace",
		"product":           "stawi_cv_hire",
		"owner_profile_id":  ownerProfileID,
		"allow_auto_access": false,
	})
	if err != nil {
		return "", "", fmt.Errorf("ats: partition properties: %w", err)
	}
	resp, err := t.Client.CreatePartition(ctx, &tenancyv1.CreatePartitionRequest{
		TenantId:    t.TenantID,
		Name:        partitionName(name),
		Description: "Stawi CV Hire workspace: " + name,
		Properties:  props,
	})
	if err != nil {
		return "", "", calendarErr("tenancy create partition", err)
	}
	p := resp.GetData()
	if p.GetId() == "" || p.GetTenantId() != t.TenantID || p.GetParentId() != "" {
		return "", "", fmt.Errorf("ats: tenancy created partition %q in %q (parent %q), want a parentless partition of %q",
			p.GetId(), p.GetTenantId(), p.GetParentId(), t.TenantID)
	}
	return p.GetTenantId(), p.GetId(), nil
}

// partitionName fits tenancy's 3-100 character name.
func partitionName(name string) string {
	n := []rune(name)
	switch {
	case len(n) > 100:
		return string(n[:100])
	case len(n) < 3:
		return name + " workspace"
	}
	return name
}

// LocalPartitions gives each dev workspace a fresh partition id without
// tenancy (AUTH_REQUIRE_JWT=false only).
type LocalPartitions struct {
	TenantID string
}

func (l LocalPartitions) CreateWorkspacePartition(context.Context, string, string) (string, string, error) {
	tenant := l.TenantID
	if tenant == "" {
		tenant = "dev-tenant"
	}
	return tenant, util.IDString(), nil
}
