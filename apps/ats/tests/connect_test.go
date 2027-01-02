package tests

import (
	"context"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

type ConnectSuite struct {
	ATSBaseTestSuite
}

func TestConnectSuite(t *testing.T) {
	suite.Run(t, new(ConnectSuite))
}

func (s *ConnectSuite) TestConnectListCreateJobAndPublish() {
	t := s.T()
	ctx, deps := s.CreateService(t)

	cli := s.devClient(ctx, deps, "t1", "p1", "rec-1")

	dash, err := cli.GetDashboard(t.Context(), &atsv1.GetDashboardRequest{})
	require.NoError(t, err)
	require.NotNil(t, dash.GetDashboard())

	create, err := cli.CreateJob(t.Context(), &atsv1.CreateJobRequest{
		Title: "Connect Role", Description: "typed API", Status: models.JobStatusOpen,
	})
	require.NoError(t, err)
	require.Equal(t, "Connect Role", create.GetJob().GetTitle())
	require.Equal(t, "stawicv-tenant", create.GetJob().GetTenantId(), "the job is in the workspace's tenancy")

	list, err := cli.ListJobs(t.Context(), &atsv1.ListJobsRequest{})
	require.NoError(t, err)
	require.NotEmpty(t, list.GetJobs())

	pubReq := &atsv1.PublishJobRequest{Id: create.GetJob().GetId()}
	pubCtx, pubInfo := connect.NewClientContext(t.Context())
	pubInfo.RequestHeader().Set("Idempotency-Key", "pub-1")
	pub, err := cli.PublishJob(pubCtx, pubReq)
	require.NoError(t, err)
	require.Equal(t, models.VisibilityPublished, pub.GetJob().GetVisibility())
	require.NotEmpty(t, pub.GetJob().GetOpportunityId())

	// Second publish with same key should still succeed (domain + interceptor).
	pub2Ctx, pub2Info := connect.NewClientContext(t.Context())
	pub2Info.RequestHeader().Set("Idempotency-Key", "pub-1")
	pub2, err := cli.PublishJob(pub2Ctx, pubReq)
	require.NoError(t, err)
	require.Equal(t, pub.GetJob().GetOpportunityId(), pub2.GetJob().GetOpportunityId())
}

// devClient is an ATS Connect client for a dev-header identity. An
// employer identity (any tenant but the candidates' stawicv-tenant) gets a
// fresh workspace it owns, sent as X-Workspace-Id on every call.
func (s *ConnectSuite) devClient(ctx context.Context, deps *Deps, tenant, partition, profile string) atsv1connect.AtsServiceClient {
	t := s.T()
	workspace := ""
	// Dev identities reuse profile ids across tests and tenants: lift the
	// per-person workspace limits for this service.
	deps.Svc.WorkspacePerOwnerDaily, deps.Svc.WorkspaceOwnedMax = 1000, 1000
	if tenant != "stawicv-tenant" {
		ws, _, err := deps.Svc.CreateWorkspace(ClaimsContext(ctx, tenant, partition, profile), "Workspace "+tenant)
		require.NoError(t, err)
		workspace = ws.ID
	}
	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{AllowDevHeaders: true, Idempotency: deps.Idempotency})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	headers := connect.ClientInterceptor(func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("X-Profile-ID", profile)
				info.RequestHeader().Set("X-Tenant-ID", tenant)
				if workspace != "" {
					info.RequestHeader().Set(handlers.WorkspaceHeader, workspace)
				}
				info.RequestHeader().Set("X-Partition-ID", partition)
			}
			return next(ctx, spec)
		}
	})
	return atsv1connect.NewAtsServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL), headers))
}

func withKey(ctx context.Context, key string) context.Context {
	c, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Idempotency-Key", key)
	return c
}

// The Idempotency-Key never replayed: a retried CreateJob made a second job.
// Now a retry with the same body gets the first response and runs nothing;
// the same key for another body is refused; another tenant's key is its own.
func (s *ConnectSuite) TestIdempotencyKey_ReplaysAndIsTenantScoped() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	tenant := "t-idem-" + util.IDString()
	cli := s.devClient(ctx, deps, tenant, "p1", "rec-1")

	req := &atsv1.CreateJobRequest{Title: "Once", Description: "retried"}
	first, err := cli.CreateJob(withKey(t.Context(), "k-1"), req)
	require.NoError(t, err)
	second, err := cli.CreateJob(withKey(t.Context(), "k-1"), req)
	require.NoError(t, err)
	require.Equal(t, first.GetJob().GetId(), second.GetJob().GetId(), "the retry is the first response")

	list, err := cli.ListJobs(t.Context(), &atsv1.ListJobsRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetJobs(), 1, "the retry created nothing")

	_, err = cli.CreateJob(withKey(t.Context(), "k-1"), &atsv1.CreateJobRequest{Title: "Different"})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "a reused key with another body is refused")

	other := s.devClient(ctx, deps, "t-idem-"+util.IDString(), "p1", "rec-2")
	theirs, err := other.CreateJob(withKey(t.Context(), "k-1"), req)
	require.NoError(t, err)
	require.NotEqual(t, first.GetJob().GetId(), theirs.GetJob().GetId(), "keys are per tenant")

	// A failed request releases its key: the corrected retry runs.
	_, err = cli.CreateJob(withKey(t.Context(), "k-2"), &atsv1.CreateJobRequest{Title: ""})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	ok, err := cli.CreateJob(withKey(t.Context(), "k-2"), &atsv1.CreateJobRequest{Title: "Fixed"})
	require.NoError(t, err)
	require.Equal(t, "Fixed", ok.GetJob().GetTitle())
}

// ApplyToJob through Connect: a candidate (own tenancy) applies to a listed
// job; the error codes are the documented ones.
func (s *ConnectSuite) TestApplyToJob_OverConnect() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	emp := s.devClient(ctx, deps, "t-emp-"+util.IDString(), "ws", "rec-1")
	job, err := emp.CreateJob(t.Context(), &atsv1.CreateJobRequest{Title: "Apply here", EmployerName: "Acme"})
	require.NoError(t, err)
	cand := s.devClient(ctx, deps, "stawicv-tenant", "stawicv-partition", "seeker-"+util.IDString())

	_, err = cand.ApplyToJob(t.Context(), &atsv1.ApplyToJobRequest{JobId: job.GetJob().GetId(), Consent: true})
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "a draft is not listed")

	_, err = emp.PublishJob(t.Context(), &atsv1.PublishJobRequest{Id: job.GetJob().GetId()})
	require.NoError(t, err)
	_, err = cand.ApplyToJob(t.Context(), &atsv1.ApplyToJobRequest{JobId: job.GetJob().GetId()})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "consent required")

	resp, err := cand.ApplyToJob(t.Context(), &atsv1.ApplyToJobRequest{JobId: job.GetJob().GetId(), Consent: true, CoverNote: "Hi"})
	require.NoError(t, err)
	require.True(t, resp.GetCreated())
	require.NotEmpty(t, resp.GetApplication().GetConsentAt())

	mine, err := cand.ListMyApplications(t.Context(), &atsv1.ListMyApplicationsRequest{})
	require.NoError(t, err)
	require.Len(t, mine.GetApplications(), 1)
	require.Equal(t, "Apply here", mine.GetApplications()[0].GetJobTitle())
	require.Equal(t, job.GetJob().GetEmployerName(), mine.GetApplications()[0].GetEmployerName(),
		"a company job's employer is its workspace/company profile name, not free text on the job")
	require.NotEqual(t, "Acme", mine.GetApplications()[0].GetEmployerName())
	require.Zero(t, mine.GetApplications()[0].GetStageRevision(), "new application has no stage transitions yet")

	_, err = emp.AdvanceApplication(t.Context(), &atsv1.AdvanceApplicationRequest{
		Id: resp.GetApplication().GetId(), ToStage: "screen",
	})
	require.NoError(t, err)
	mine, err = cand.ListMyApplications(t.Context(), &atsv1.ListMyApplicationsRequest{})
	require.NoError(t, err)
	require.Len(t, mine.GetApplications(), 1)
	require.Equal(t, int64(1), mine.GetApplications()[0].GetStageRevision(),
		"candidate application view exposes the ATS stage revision for fallback dedupe")

	pipeline, err := emp.ListApplications(t.Context(), &atsv1.ListApplicationsRequest{JobId: job.GetJob().GetId()})
	require.NoError(t, err)
	require.Len(t, pipeline.GetApplications(), 1)
	require.Equal(t, "Hi", pipeline.GetApplications()[0].GetCoverNote())
}
