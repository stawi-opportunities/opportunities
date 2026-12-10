package handlers

import (
	"context"
	"fmt"
	"slices"
	"strings"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/common/v3/permissions"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// WorkspaceHeader names the workspace an employer RPC acts in.
const WorkspaceHeader = "X-Workspace-Id"

// selfService are the only procedures that run without a workspace: each
// checks inside that the caller acts only on their own data.
var selfService = map[string]struct{}{
	atsv1connect.AtsServiceCreateWorkspaceProcedure:      {},
	atsv1connect.AtsServiceListMyWorkspacesProcedure:     {},
	atsv1connect.AtsServiceAcceptInviteProcedure:         {},
	atsv1connect.AtsServiceApplyToJobProcedure:           {},
	atsv1connect.AtsServiceListMyApplicationsProcedure:   {},
	atsv1connect.AtsServiceDeleteMyApplicationsProcedure: {},
	atsv1connect.AtsServiceListMyInterviewsProcedure:     {},
	atsv1connect.AtsServiceListMyInterviewSlotsProcedure: {},
	atsv1connect.AtsServiceBookMyInterviewProcedure:      {},
	// Free job posts: the caller's own posts in the Stawi CV partition.
	atsv1connect.AtsServiceGetPostingConfigProcedure: {},
	atsv1connect.AtsServiceCreatePostProcedure:       {},
	atsv1connect.AtsServiceListMyPostsProcedure:      {},
	atsv1connect.AtsServiceGetMyPostProcedure:        {},
	atsv1connect.AtsServiceUpdateMyPostProcedure:     {},
	atsv1connect.AtsServiceCloseMyPostProcedure:      {},
	atsv1connect.AtsServiceRenewMyPostProcedure:      {},
	atsv1connect.AtsServiceClaimPostDraftProcedure:   {},
	atsv1connect.AtsServiceBuyPostPackProcedure:      {},
	atsv1connect.AtsServiceGetPostPaymentProcedure:   {},
}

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
// Only the self-service RPCs named in selfService (no workspace: the
// caller's own workspaces, accepting an invite, a candidate's own
// applications and interviews) pass through unbound. Any other procedure
// without method_permissions is refused: an RPC added without either is
// denied, never left open.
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
				if _, ok := selfService[spec.Procedure]; ok {
					return next(ctx, spec, stream)
				}
				return connect.NewError(connect.CodePermissionDenied, "ats: procedure is not available")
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

// bindWorkspace returns ctx acting in ws's own partition as the same
// profile, with the workspace recorded.
func bindWorkspace(ctx context.Context, ws *models.Workspace, role string) (context.Context, error) {
	ctx, err := business.BindPartition(ctx, ws.DataTenantID, ws.DataPartitionID)
	if err != nil {
		return ctx, err
	}
	return business.WithWorkspace(ctx, ws, role), nil
}
