package handlers

import (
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

// The candidate RPCs carry no function permission (a candidate has no role
// in the employer's workspace); every employer RPC does.
func TestProcedureMap_CandidateRPCsAreSelfService(t *testing.T) {
	procMap := permissions.BuildProcedureMap(ServiceDescriptor())
	for _, p := range []string{"/ats.v1.AtsService/ApplyToJob", "/ats.v1.AtsService/ListMyApplications"} {
		_, gated := procMap[p]
		require.False(t, gated, "%s must not require a service_ats permission", p)
	}
	methods := ServiceDescriptor().Methods()
	for i := range methods.Len() {
		name := string(methods.Get(i).Name())
		if name == "ApplyToJob" || name == "ListMyApplications" {
			continue
		}
		require.NotEmpty(t, procMap["/ats.v1.AtsService/"+name], "%s must require a permission", name)
	}
}
