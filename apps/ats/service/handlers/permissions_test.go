package handlers

import (
	"slices"
	"testing"

	"github.com/antinvestor/common/v3/permissions"
	"github.com/stretchr/testify/require"
)

func TestServiceDescriptorAndProcedureMap(t *testing.T) {
	sd := ServiceDescriptor()
	require.NotNil(t, sd)
	require.Equal(t, "AtsService", string(sd.Name()))

	meta := permissions.ForService(sd)
	require.Equal(t, "service_ats", meta.Namespace)
	require.Contains(t, meta.Permissions, "ats_job_manage")
	require.Contains(t, meta.Permissions, "ats_hire")

	procMap := permissions.BuildProcedureMap(sd)
	require.NotEmpty(t, procMap)
	// Sample procedures
	require.Contains(t, procMap["/ats.v1.AtsService/ListJobs"], "ats_job_view")
	require.Contains(t, procMap["/ats.v1.AtsService/CreateJob"], "ats_job_manage")
	require.Contains(t, procMap["/ats.v1.AtsService/HireApplication"], "ats_hire")
	require.Contains(t, procMap["/ats.v1.AtsService/PublishJob"], "ats_publish")
	require.Contains(t, procMap["/ats.v1.AtsService/ScreenSummary"], "ats_ai_use")
}

// The self-service RPCs (candidate apply and applications, the caller's
// own workspaces, accepting an invite) carry no permission and are not
// workspace-bound; every employer RPC carries one, so the workspace
// interceptor requires a membership for it.
func TestProcedureMap_CandidateRPCsAreSelfService(t *testing.T) {
	procMap := permissions.BuildProcedureMap(ServiceDescriptor())
	selfService := []string{"ApplyToJob", "ListMyApplications", "CreateWorkspace", "ListMyWorkspaces", "AcceptInvite"}
	for _, name := range selfService {
		p := "/ats.v1.AtsService/" + name
		_, gated := procMap[p]
		require.False(t, gated, "%s must not require a service_ats permission", p)
	}
	methods := ServiceDescriptor().Methods()
	for i := range methods.Len() {
		name := string(methods.Get(i).Name())
		if slices.Contains(selfService, name) {
			continue
		}
		require.NotEmpty(t, procMap["/ats.v1.AtsService/"+name], "%s must require a permission", name)
	}
}

// The role matrix comes from ats.proto: an owner may manage members, a
// recruiter runs the hiring workflow, an interviewer cannot create or
// publish jobs, hire or manage members.
func TestRolePermissions(t *testing.T) {
	perms := rolePermissions()
	cases := []struct {
		role, perm string
		want       bool
	}{
		{"owner", "ats_members_manage", true},
		{"owner", "ats_publish", true},
		{"recruiter", "ats_job_manage", true},
		{"recruiter", "ats_hire", true},
		{"recruiter", "ats_members_manage", false},
		{"recruiter", "ats_members_view", true},
		{"interviewer", "ats_interview_manage", true},
		{"interviewer", "ats_job_view", true},
		{"interviewer", "ats_job_manage", false},
		{"interviewer", "ats_publish", false},
		{"interviewer", "ats_hire", false},
		{"interviewer", "ats_members_manage", false},
		{"stranger", "ats_job_view", false},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, slices.Contains(perms[tc.role], tc.perm), "%s %s", tc.role, tc.perm)
	}
}
