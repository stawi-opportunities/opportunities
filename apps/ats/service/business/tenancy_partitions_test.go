package business_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

type fakeTenancy struct {
	tenancyv1connect.UnimplementedTenancyServiceHandler
	got  *tenancyv1.CreatePartitionRequest
	resp *tenancyv1.PartitionObject
}

func (f *fakeTenancy) CreatePartition(_ context.Context, req *tenancyv1.CreatePartitionRequest) (*tenancyv1.CreatePartitionResponse, error) {
	f.got = req
	if f.resp != nil {
		return &tenancyv1.CreatePartitionResponse{Data: f.resp}, nil
	}
	return &tenancyv1.CreatePartitionResponse{Data: &tenancyv1.PartitionObject{Id: "ws-part", TenantId: req.GetTenantId(), ParentId: req.GetParentId()}}, nil
}

func tenancyClient(t *testing.T, f *fakeTenancy) tenancyv1connect.TenancyServiceClient {
	server := connect.NewServer()
	tenancyv1connect.RegisterTenancyServiceHandler(server, f)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return tenancyv1connect.NewTenancyServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}

// Workspace partitions are parentless partitions of the configured Stawi
// CV tenant (no inherited membership), not auto-accessible, and tagged.
func TestTenancyPartitions_CreatesAParentlessTaggedPartition(t *testing.T) {
	f := &fakeTenancy{}
	p := business.TenancyPartitions{Client: tenancyClient(t, f), TenantID: "d7gi6lkpf2t67dlsqre0"}
	tenant, part, err := p.CreateWorkspacePartition(context.Background(), "Acme Ltd", "owner-1")
	require.NoError(t, err)
	require.Equal(t, "d7gi6lkpf2t67dlsqre0", tenant)
	require.Equal(t, "ws-part", part)
	require.Equal(t, "d7gi6lkpf2t67dlsqre0", f.got.GetTenantId())
	require.Empty(t, f.got.GetParentId(), "no parent: nothing inherited")
	props := f.got.GetProperties().AsMap()
	require.Equal(t, "hire_workspace", props["kind"])
	require.Equal(t, false, props["allow_auto_access"])
	require.GreaterOrEqual(t, len(f.got.GetDescription()), 10, "tenancy requires a 10+ character description")
}

func TestTenancyPartitions_RefusesAPartitionOutsideTheTenantOrWithAParent(t *testing.T) {
	for name, resp := range map[string]*tenancyv1.PartitionObject{
		"another tenant": {Id: "x", TenantId: "other-tenant"},
		"with a parent":  {Id: "x", TenantId: "d7gi6lkpf2t67dlsqre0", ParentId: "d7gi6lkpf2t67dlsqreg"},
		"no id":          {TenantId: "d7gi6lkpf2t67dlsqre0"},
	} {
		t.Run(name, func(t *testing.T) {
			p := business.TenancyPartitions{Client: tenancyClient(t, &fakeTenancy{resp: resp}), TenantID: "d7gi6lkpf2t67dlsqre0"}
			_, _, err := p.CreateWorkspacePartition(context.Background(), "Acme", "o")
			require.Error(t, err)
		})
	}
	_, _, err := business.TenancyPartitions{}.CreateWorkspacePartition(context.Background(), "Acme", "o")
	require.ErrorIs(t, err, models.ErrUnavailable, "unconfigured provisioning refuses")
}
