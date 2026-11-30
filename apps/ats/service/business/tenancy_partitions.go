package business

import (
	"context"
	"errors"
	"fmt"
	"time"

	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// TenancyPartitions creates workspace partitions with tenancy's
// CreatePartition, as the ATS service account. Each workspace partition is
// a child of the Stawi CV Hire container partition (ContainerID), never of
// the Stawi CV partition: that one's tenancy_access membership (every
// Stawi CV user) would make every user a member of every workspace. Tenant
// and container are fixed by config, never taken from a request, and the
// created partition is checked to be exactly that. allow_auto_access is
// off: nobody gains access to a workspace partition by signing in.
type TenancyPartitions struct {
	Client   tenancyv1connect.TenancyServiceClient
	TenantID string
	// ContainerID is the "Stawi CV Hire" container partition of TenantID:
	// itself parentless, with no members and auto access off. Workspaces are
	// its children, so they inherit its empty membership (never the Stawi
	// CV partition's), and service_ats's tenancy, calendar and notification
	// grants are trees anchored on it.
	ContainerID string
}

// asContainer makes the tenancy call act in the container partition:
// tenancy checks service_ats's grant there (the partition interceptor
// sends it as X-Tenant-Id / X-Partition-Id).
func (t TenancyPartitions) asContainer(ctx context.Context) context.Context {
	return util.SetTenancy(ctx, partitionTenancy{tenant: t.TenantID, partition: t.ContainerID})
}

func (t TenancyPartitions) CreateWorkspacePartition(ctx context.Context, workspaceID, name, ownerProfileID string) (string, string, error) {
	if t.Client == nil || t.TenantID == "" || t.ContainerID == "" {
		return "", "", fmt.Errorf("%w: tenancy client, tenant and container required", models.ErrUnavailable)
	}
	props, err := structpb.NewStruct(map[string]any{
		"kind":              workspaceKind,
		"product":           "stawi_cv_hire",
		"workspace_id":      workspaceID,
		"owner_profile_id":  ownerProfileID,
		"allow_auto_access": false,
	})
	if err != nil {
		return "", "", fmt.Errorf("ats: partition properties: %w", err)
	}
	resp, err := t.Client.CreatePartition(t.asContainer(ctx), &tenancyv1.CreatePartitionRequest{
		TenantId:    t.TenantID,
		ParentId:    t.ContainerID,
		Name:        partitionName(name),
		Description: "Stawi CV Hire workspace: " + name,
		Properties:  props,
	})
	if err != nil {
		return "", "", tenancyErr("create partition", err)
	}
	p := resp.GetData()
	if err := t.checkWorkspacePartition(p); err != nil {
		// Never use a partition that is not exactly what was asked for; it
		// is not removed either (it may not be ours to remove).
		return "", "", err
	}
	return p.GetTenantId(), p.GetId(), nil
}

const workspaceKind = "hire_workspace"

// checkWorkspacePartition accepts only a child of the container in the
// configured tenant, tagged as a Hire workspace with auto access off.
func (t TenancyPartitions) checkWorkspacePartition(p *tenancyv1.PartitionObject) error {
	props := p.GetProperties().GetFields()
	auto, autoSet := props["allow_auto_access"]
	switch {
	case p.GetId() == "":
		return fmt.Errorf("%w: tenancy returned no partition", models.ErrTenancy)
	case p.GetTenantId() != t.TenantID:
		return fmt.Errorf("%w: partition %q is in tenant %q, want %q", models.ErrTenancy, p.GetId(), p.GetTenantId(), t.TenantID)
	case p.GetParentId() != t.ContainerID:
		return fmt.Errorf("%w: partition %q has parent %q, want the container %q", models.ErrTenancy, p.GetId(), p.GetParentId(), t.ContainerID)
	case props["kind"].GetStringValue() != workspaceKind:
		return fmt.Errorf("%w: partition %q is not tagged %s", models.ErrTenancy, p.GetId(), workspaceKind)
	case !autoSet || auto.GetBoolValue():
		return fmt.Errorf("%w: partition %q must have allow_auto_access off", models.ErrTenancy, p.GetId())
	}
	return nil
}

// RemoveWorkspacePartition removes an orphan workspace partition.
func (t TenancyPartitions) RemoveWorkspacePartition(ctx context.Context, partitionID string) error {
	if t.Client == nil {
		return fmt.Errorf("%w: tenancy client required", models.ErrUnavailable)
	}
	// service_ats's grant reaches a new partition asynchronously (seconds):
	// a refusal right after creating it is retried.
	var err error
	for attempt := range removeAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return tenancyErr("remove partition", ctx.Err())
			case <-time.After(removeBackoff << (attempt - 1)):
			}
		}
		_, err = t.Client.RemovePartition(t.asContainer(ctx), &tenancyv1.RemovePartitionRequest{Id: partitionID})
		if err == nil || connect.CodeOf(err) == connect.CodeNotFound {
			return nil // removed (now or before)
		}
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			break
		}
	}
	return tenancyErr("remove partition", err)
}

// Orphan removal retries: 0.5s, 1s, 2s, 4s.
var (
	removeAttempts = 5
	removeBackoff  = 500 * time.Millisecond
)

// tenancyErr maps a tenancy failure: a refused request is an ATS
// configuration or grant problem, never the caller's, so every failure is
// ErrTenancy (Unavailable) with the tenancy code kept in the message.
func tenancyErr(op string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return fmt.Errorf("%w: %s: %s: %s", models.ErrTenancy, op, ce.Code(), ce.Message())
	}
	return fmt.Errorf("%w: %s: %w", models.ErrTenancy, op, err)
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

func (l LocalPartitions) CreateWorkspacePartition(context.Context, string, string, string) (string, string, error) {
	tenant := l.TenantID
	if tenant == "" {
		tenant = "dev-tenant"
	}
	return tenant, util.IDString(), nil
}

func (LocalPartitions) RemoveWorkspacePartition(context.Context, string) error { return nil }
