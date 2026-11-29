package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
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

	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{
		AllowDevHeaders: true,
		Idempotency:     deps.Idempotency,
	})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	devHeaders := connect.ClientInterceptor(func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("X-Profile-ID", "rec-1")
				info.RequestHeader().Set("X-Tenant-ID", "t1")
				info.RequestHeader().Set("X-Partition-ID", "p1")
			}
			return next(ctx, spec)
		}
	})
	cli := atsv1connect.NewAtsServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL), devHeaders))

	dash, err := cli.GetDashboard(t.Context(), &atsv1.GetDashboardRequest{})
	require.NoError(t, err)
	require.NotNil(t, dash.GetDashboard())

	create, err := cli.CreateJob(t.Context(), &atsv1.CreateJobRequest{
		Title: "Connect Role", Description: "typed API", Status: models.JobStatusOpen,
	})
	require.NoError(t, err)
	require.Equal(t, "Connect Role", create.GetJob().GetTitle())
	require.Equal(t, "t1", create.GetJob().GetTenantId())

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
