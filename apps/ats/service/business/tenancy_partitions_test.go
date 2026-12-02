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
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

type fakeTenancy struct {
	tenancyv1connect.UnimplementedTenancyServiceHandler
	got       *tenancyv1.CreatePartitionRequest
	resp      *tenancyv1.PartitionObject
	err       error
	removed   []string
	removeErr []error // returned by successive RemovePartition calls
	// partitions are the X-Partition-Id each call acted in.
	partitions []string
}

func (f *fakeTenancy) RemovePartition(ctx context.Context, req *tenancyv1.RemovePartitionRequest) (*tenancyv1.RemovePartitionResponse, error) {
	f.record(ctx)
	if len(f.removeErr) > 0 {
		err := f.removeErr[0]
		f.removeErr = f.removeErr[1:]
		if err != nil {
			return nil, err
		}
	}
	f.removed = append(f.removed, req.GetId())
	return &tenancyv1.RemovePartitionResponse{}, nil
}

func (f *fakeTenancy) record(ctx context.Context) {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		f.partitions = append(f.partitions, info.RequestHeader().Get("X-Tenant-Id")+"/"+info.RequestHeader().Get("X-Partition-Id"))
	}
}

func (f *fakeTenancy) CreatePartition(ctx context.Context, req *tenancyv1.CreatePartitionRequest) (*tenancyv1.CreatePartitionResponse, error) {
	f.record(ctx)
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
	// The production client's partition interceptor sends the context
	// tenancy as X-Tenant-Id / X-Partition-Id.
	return tenancyv1connect.NewTenancyServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL),
		interceptors.NewPartitionInfoInterceptor("test")))
}

const (
	hireTenant    = "d7gi6lkpf2t67dlsqre0"
	hireContainer = "dc6fbhjfukkp5dr673hg"
)

func provisioner(c tenancyv1connect.TenancyServiceClient) business.TenancyPartitions {
	return business.TenancyPartitions{Client: c, TenantID: hireTenant, ContainerID: hireContainer}
}

// Workspace partitions are children of the Stawi CV Hire container (its
// empty membership, never the Stawi CV partition's), not auto-accessible,
// tagged, and created acting in the container (where the grant is).
func TestTenancyPartitions_CreatesATaggedChildOfTheContainer(t *testing.T) {
	f := &fakeTenancy{}
	p := provisioner(tenancyClient(t, f))
	tenant, part, err := p.CreateWorkspacePartition(context.Background(), "ws-1", "Acme Ltd", "owner-1")
	require.NoError(t, err)
	require.Equal(t, "d7gi6lkpf2t67dlsqre0", tenant)
	require.Equal(t, "ws-part", part)
	require.Equal(t, "d7gi6lkpf2t67dlsqre0", f.got.GetTenantId())
	require.Equal(t, hireContainer, f.got.GetParentId(), "under the container, never the Stawi CV partition")
	require.Equal(t, []string{hireTenant + "/" + hireContainer}, f.partitions, "acts in the container")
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
		"another tenant":    {Id: "x", TenantId: "other-tenant", ParentId: hireContainer, Properties: ok},
		"another parent":    {Id: "x", TenantId: tenant, ParentId: "d7gi6lkpf2t67dlsqreg", Properties: ok},
		"parentless":        {Id: "x", TenantId: tenant, Properties: ok},
		"no id":             {TenantId: tenant, ParentId: hireContainer, Properties: ok},
		"not tagged":        {Id: "x", TenantId: tenant, ParentId: hireContainer, Properties: tagged("other", false)},
		"auto access on":    {Id: "x", TenantId: tenant, ParentId: hireContainer, Properties: tagged("hire_workspace", true)},
		"auto access unset": {Id: "x", TenantId: tenant, ParentId: hireContainer, Properties: tagged("hire_workspace", nil)},
	} {
		t.Run(name, func(t *testing.T) {
			p := provisioner(tenancyClient(t, &fakeTenancy{resp: resp}))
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
	p := provisioner(tenancyClient(t, f))
	_, _, err := p.CreateWorkspacePartition(context.Background(), "ws", "Acme", "o")
	require.ErrorIs(t, err, models.ErrTenancy)
	require.NotErrorIs(t, err, models.ErrForbidden)

	// The grant reaches a new partition within seconds: a refusal right
	// after creating it is retried; another failure is not.
	denied := connect.NewError(connect.CodePermissionDenied, "grant not there yet")
	f.removeErr = []error{denied, nil}
	f.partitions = nil
	require.NoError(t, p.RemoveWorkspacePartition(context.Background(), "orphan-1"))
	require.Equal(t, []string{"orphan-1"}, f.removed)
	require.Equal(t, []string{hireTenant + "/" + hireContainer, hireTenant + "/" + hireContainer}, f.partitions)
	// Already gone counts as removed; another failure is not retried.
	f.removeErr = []error{connect.NewError(connect.CodeNotFound, "gone")}
	require.NoError(t, p.RemoveWorkspacePartition(context.Background(), "orphan-2"))
	f.removeErr = []error{connect.NewError(connect.CodeInternal, "boom")}
	require.ErrorIs(t, p.RemoveWorkspacePartition(context.Background(), "orphan-3"), models.ErrTenancy)
}
