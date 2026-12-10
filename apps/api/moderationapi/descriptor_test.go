package moderationapi_test

import (
	"sort"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/common/v3/permissions"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/stawi-opportunities/opportunities/apps/api/moderationapi"
)

// The permission manifest is the security schema: crawl_operate stays owner
// and admin only (as production's OPL), moderators get moderation_manage only.
func TestServicePermissions_RoleBindings(t *testing.T) {
	sp := permissions.ForService(moderationapi.ServiceDescriptor())
	require.Equal(t, "service_opportunities", sp.Namespace)
	require.ElementsMatch(t, []string{"crawl_operate", "moderation_manage"}, sp.Permissions)

	opts, ok := moderationapi.ServiceDescriptor().Options().(*descriptorpb.ServiceOptions)
	require.True(t, ok)
	decl, ok := proto.GetExtension(opts, commonv1.E_ServicePermissions).(*commonv1.ServicePermissions)
	require.True(t, ok)
	got := map[commonv1.StandardRole][]string{}
	for _, b := range decl.GetRoleBindings() {
		perms := append([]string{}, b.GetPermissions()...)
		sort.Strings(perms)
		got[b.GetRole()] = perms
	}
	require.Equal(t, map[commonv1.StandardRole][]string{
		commonv1.StandardRole_ROLE_OWNER:     {"crawl_operate", "moderation_manage"},
		commonv1.StandardRole_ROLE_ADMIN:     {"crawl_operate", "moderation_manage"},
		commonv1.StandardRole_ROLE_MODERATOR: {"moderation_manage"},
	}, got)
}

func TestEveryRPCRequiresModerationManage(t *testing.T) {
	procs := permissions.BuildProcedureMap(moderationapi.ServiceDescriptor())
	methods := moderationapi.ServiceDescriptor().Methods()
	require.Len(t, procs, methods.Len())
	for proc, perms := range procs {
		require.Equal(t, []string{"moderation_manage"}, perms, proc)
	}
}

func adminManifest(t *testing.T) *commonv1.AdminManifest {
	t.Helper()
	opts, ok := moderationapi.ServiceDescriptor().Options().(*descriptorpb.ServiceOptions)
	require.True(t, ok)
	m, ok := proto.GetExtension(opts, commonv1.E_AdminManifest).(*commonv1.AdminManifest)
	require.True(t, ok)
	require.NotNil(t, m)
	return m
}

func TestAdminManifest_StawiCVWizard(t *testing.T) {
	m := adminManifest(t)
	require.EqualValues(t, 1, m.GetSchemaVersion())
	require.Equal(t, "service_opportunities", m.GetService())
	require.Len(t, m.GetWizards(), 1)
	w := m.GetWizards()[0]
	require.Equal(t, "stawi_cv", w.GetId())
	require.Equal(t, "Stawi CV moderation", w.GetTitle())
	require.Equal(t, commonv1.Scope_PARTITION, w.GetScope())
	require.Len(t, w.GetSteps(), 1)
	step := w.GetSteps()[0]
	require.Equal(t, "Alert contacts", step.GetTitle())
	require.Len(t, step.GetFields(), 1)
	require.Equal(t, commonv1.FieldType_CONTACT, step.GetFields()[0].GetType())
	require.Contains(t, step.GetFields()[0].GetHelp(), "Users & roles")

	// Tenancy refuses a manifest naming a procedure without a permission.
	procs := permissions.BuildProcedureMap(moderationapi.ServiceDescriptor())
	for _, rpc := range []*commonv1.Rpc{w.GetCheck(), step.GetLoad(), step.GetSave()} {
		require.Contains(t, procs, rpc.GetProcedure())
	}
}
