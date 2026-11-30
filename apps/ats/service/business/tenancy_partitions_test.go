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
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

type fakeTenancy struct {
	tenancyv1connect.UnimplementedTenancyServiceHandler
	got     *tenancyv1.CreatePartitionRequest
	resp    *tenancyv1.PartitionObject
	err     error
	removed []string
}

func (f *fakeTenancy) RemovePartition(_ context.Context, req *tenancyv1.RemovePartitionRequest) (*tenancyv1.RemovePartitionResponse, error) {
	f.removed = append(f.removed, req.GetId())
	return &tenancyv1.RemovePartitionResponse{}, nil
}

func (f *fakeTenancy) CreatePartition(_ context.Context, req *tenancyv1.CreatePartitionRequest) (*tenancyv1.CreatePartitionResponse, error) {
	f.got = req
	if f.err != nil {
		return nil, f.err
	}
	if f.resp != nil {
		return &tenancyv1.CreatePartitionResponse{Data: f.resp}, nil
	}
	// Tenancy echoes the request's properties on the created partition.
	return &tenancyv1.CreatePartitionResponse{Data: &tenancyv1.PartitionObject{
		Id: "ws-part", TenantId: req.GetTenantId(), ParentId: req.GetParentId(), Properties: req.GetProperties(),
	}}, nil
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
	tenant, part, err := p.CreateWorkspacePartition(context.Background(), "ws-1", "Acme Ltd", "owner-1")
	require.NoError(t, err)
	require.Equal(t, "d7gi6lkpf2t67dlsqre0", tenant)
	require.Equal(t, "ws-part", part)
	require.Equal(t, "d7gi6lkpf2t67dlsqre0", f.got.GetTenantId())
	require.Empty(t, f.got.GetParentId(), "no parent: nothing inherited")
	props := f.got.GetProperties().AsMap()
	require.Equal(t, "hire_workspace", props["kind"])
	require.Equal(t, false, props["allow_auto_access"])
	require.Equal(t, "ws-1", props["workspace_id"], "an orphan partition names its workspace")
	require.GreaterOrEqual(t, len(f.got.GetDescription()), 10, "tenancy requires a 10+ character description")
}

func TestTenancyPartitions_RefusesAPartitionOutsideTheTenantOrWithAParent(t *testing.T) {
	tagged := func(kind string, auto any) *structpb.Struct {
		m := map[string]any{"kind": kind}
		if auto != nil {
			m["allow_auto_access"] = auto
		}
		st, err := structpb.NewStruct(m)
		require.NoError(t, err)
		return st
	}
	const tenant = "d7gi6lkpf2t67dlsqre0"
	ok := tagged("hire_workspace", false)
	for name, resp := range map[string]*tenancyv1.PartitionObject{
		"another tenant":    {Id: "x", TenantId: "other-tenant", Properties: ok},
		"with a parent":     {Id: "x", TenantId: tenant, ParentId: "d7gi6lkpf2t67dlsqreg", Properties: ok},
		"no id":             {TenantId: tenant, Properties: ok},
		"not tagged":        {Id: "x", TenantId: tenant, Properties: tagged("other", false)},
		"auto access on":    {Id: "x", TenantId: tenant, Properties: tagged("hire_workspace", true)},
		"auto access unset": {Id: "x", TenantId: tenant, Properties: tagged("hire_workspace", nil)},
	} {
		t.Run(name, func(t *testing.T) {
			p := business.TenancyPartitions{Client: tenancyClient(t, &fakeTenancy{resp: resp}), TenantID: tenant}
			_, _, err := p.CreateWorkspacePartition(context.Background(), "ws", "Acme", "o")
			require.ErrorIs(t, err, models.ErrTenancy)
		})
	}
	_, _, err := business.TenancyPartitions{}.CreateWorkspacePartition(context.Background(), "ws", "Acme", "o")
	require.ErrorIs(t, err, models.ErrUnavailable, "unconfigured provisioning refuses")
}

// A tenancy refusal is a tenancy failure (Unavailable), never shown as the
// caller's fault; RemoveWorkspacePartition removes by id.
func TestTenancyPartitions_TenancyErrorsAndRemove(t *testing.T) {
	f := &fakeTenancy{err: connect.NewError(connect.CodePermissionDenied, "no partition_manage")}
	p := business.TenancyPartitions{Client: tenancyClient(t, f), TenantID: "t"}
	_, _, err := p.CreateWorkspacePartition(context.Background(), "ws", "Acme", "o")
	require.ErrorIs(t, err, models.ErrTenancy)
	require.NotErrorIs(t, err, models.ErrForbidden)

	require.NoError(t, p.RemoveWorkspacePartition(context.Background(), "orphan-1"))
	require.Equal(t, []string{"orphan-1"}, f.removed)
}
