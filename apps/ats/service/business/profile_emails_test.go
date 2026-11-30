package business_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
)

type fakeProfile struct {
	profilev1connect.UnimplementedProfileServiceHandler
	partition string
}

func (f *fakeProfile) GetById(ctx context.Context, req *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error) {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		f.partition = info.RequestHeader().Get("X-Tenant-Id") + "/" + info.RequestHeader().Get("X-Partition-Id")
	}
	if req.GetId() == "nobody" {
		return nil, connect.NewError(connect.CodeNotFound, "no profile")
	}
	return &profilev1.GetByIdResponse{Data: &profilev1.ProfileObject{Id: req.GetId(), Contacts: []*profilev1.ContactObject{
		{Type: profilev1.ContactType_EMAIL, Detail: "Me@Example.com", Verified: true},
	}}}, nil
}

// The lookup acts in the Stawi CV partition (where service_ats's
// profile_view grant is), not the caller's or a workspace's.
func TestProfileEmails_ActsInTheStawiCVPartition(t *testing.T) {
	f := &fakeProfile{}
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, f)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL),
		interceptors.NewPartitionInfoInterceptor("test")))

	p := business.ProfileEmails{Client: cli, TenantID: "d7gi6lkpf2t67dlsqre0", PartitionID: "d7gi6lkpf2t67dlsqreg"}
	got, err := p.VerifiedEmails(context.Background(), "me")
	require.NoError(t, err)
	require.Equal(t, []string{"me@example.com"}, got)
	require.Equal(t, "d7gi6lkpf2t67dlsqre0/d7gi6lkpf2t67dlsqreg", f.partition)

	none, err := p.VerifiedEmails(context.Background(), "nobody")
	require.NoError(t, err, "no profile: no verified emails")
	require.Empty(t, none)
}
