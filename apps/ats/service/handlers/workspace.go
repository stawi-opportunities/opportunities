package handlers

import (
	"context"
	"fmt"
	"slices"
	"strings"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/common/v3/permissions"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// WorkspaceHeader names the workspace an employer RPC acts in.
const WorkspaceHeader = "X-Workspace-Id"

// roleBindings maps each workspace role to the proto role whose
// permissions it gets (ats.proto service_permissions role_bindings).
var roleBindings = map[string]commonv1.StandardRole{
	models.RoleOwner:       commonv1.StandardRole_ROLE_OWNER,
	models.RoleRecruiter:   commonv1.StandardRole_ROLE_OPERATOR,
	models.RoleInterviewer: commonv1.StandardRole_ROLE_MEMBER,
}

// rolePermissions is the permission set of each workspace role, read from
// the proto (the single source of the role → permission matrix).
func rolePermissions() map[string][]string {
	byStd := map[commonv1.StandardRole][]string{}
	if opts, ok := ServiceDescriptor().Options().(*descriptorpb.ServiceOptions); ok && opts != nil {
		if ext, ok := proto.GetExtension(opts, commonv1.E_ServicePermissions).(*commonv1.ServicePermissions); ok && ext != nil {
			for _, rb := range ext.GetRoleBindings() {
				byStd[rb.GetRole()] = rb.GetPermissions()
			}
		}
	}
	out := map[string][]string{}
	for role, std := range roleBindings {
		out[role] = byStd[std]
	}
	return out
}

// WorkspaceInterceptor makes the workspace the authority for every
// employer RPC (each RPC with method_permissions in ats.proto):
//
//  1. the call must name a workspace (X-Workspace-Id);
//  2. the caller (the authenticated profile) must be a member: checked
//     server-side, so a header naming someone else's workspace is refused;
//  3. the member's role must hold every permission the RPC declares;
//  4. the request is then bound to the workspace's tenancy partition:
//     the security claims, Frame's tenancy (RLS) claims and the context
//     tenancy all name it, so every query, row written and downstream call
//     (calendar) is scoped to that workspace.
//
// Self-service RPCs (no method_permissions: candidate apply, the caller's
// own workspaces, accepting an invite) pass through unbound.
type WorkspaceInterceptor struct {
	Service *business.Service
}

func (w WorkspaceInterceptor) Interceptor() connect.ServerInterceptor {
	procMap := permissions.BuildProcedureMap(ServiceDescriptor())
	allowed := rolePermissions()
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			required, scoped := procMap[spec.Procedure]
			if !scoped {
				return next(ctx, spec, stream)
			}
			info, ok := connect.CallInfoForServerContext(ctx)
			if !ok {
				return connect.NewError(connect.CodePermissionDenied, "ats: workspace required")
			}
			wsID := strings.TrimSpace(info.RequestHeader().Get(WorkspaceHeader))
			ws, role, err := w.Service.ResolveWorkspace(ctx, wsID)
			if err != nil {
				return mapConnectErr(ctx, err)
			}
			for _, p := range required {
				if !slices.Contains(allowed[role], p) {
					return connect.NewError(connect.CodePermissionDenied,
						fmt.Sprintf("ats: the %s role cannot do this (%s)", role, p))
				}
			}
			bound, err := bindWorkspace(ctx, ws, role)
			if err != nil {
				return mapConnectErr(ctx, err)
			}
			return next(bound, spec, stream)
		}
	}
}

// workspaceTenancy is the workspace partition as util.TenancyInfo.
type workspaceTenancy struct{ tenant, partition string }

func (t workspaceTenancy) GetTenantID() string    { return t.tenant }
func (t workspaceTenancy) GetPartitionID() string { return t.partition }
func (t workspaceTenancy) GetAccessID() string    { return "" }

// bindWorkspace returns ctx acting in ws's partition as the same profile.
func bindWorkspace(ctx context.Context, ws *models.Workspace, role string) (context.Context, error) {
	c := security.ClaimsFromContext(ctx)
	if c == nil {
		return ctx, fmt.Errorf("%w: missing claims", models.ErrForbidden)
	}
	bound := *c
	bound.TenantID, bound.PartitionID, bound.AccessID = ws.TenantID, ws.PartitionID, ""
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
	// claims): make that the workspace too, so nothing can override it.
	ctx = util.SetTenancy(ctx, workspaceTenancy{tenant: ws.TenantID, partition: ws.PartitionID})
	ctx = tenancy.WithClaims(ctx, &tenancy.Claims{TenantID: ws.TenantID, PartitionIDs: []string{ws.PartitionID}})
	return business.WithWorkspace(ctx, ws, role), nil
}
