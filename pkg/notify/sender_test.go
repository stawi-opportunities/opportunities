package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/pitabwire/util"
)

type headerCapture struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu     sync.Mutex
	tenant []string
	part   []string
}

func (h *headerCapture) Send(ctx context.Context, _ *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	info, _ := connect.CallInfoForServerContext(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tenant = append(h.tenant, info.RequestHeader().Get("X-Tenant-Id"))
	h.part = append(h.part, info.RequestHeader().Get("X-Partition-Id"))
	return nil
}

type tenancy struct{ t, p string }

func (x tenancy) GetTenantID() string    { return x.t }
func (x tenancy) GetPartitionID() string { return x.p }
func (x tenancy) GetAccessID() string    { return "" }

// Product mail is sent under the product partition (whose support contact
// is the From address), never the employer's partition from the request
// context and never the service account's own partition (no headers).
func TestFromPartition_StampsTheProductPartitionOnEverySend(t *testing.T) {
	capture := &headerCapture{}
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// The production stack (connection.NewConnectClientBase) installs this
	// interceptor; it reads the context tenancy.
	raw := notificationv1connect.NewNotificationServiceClient(connect.NewClient(
		connecthttp.NewTransport(srv.Client(), srv.URL),
		interceptors.NewPartitionInfoInterceptor("test"),
	))
	cli, err := FromPartition(raw, SenderPartition{TenantID: "stawicv-tenant", PartitionID: "stawicv-partition"})
	if err != nil {
		t.Fatal(err)
	}

	contexts := map[string]context.Context{
		"background drain (no tenancy)": context.Background(),
		"employer request":              util.SetTenancy(context.Background(), tenancy{"employer-t", "employer-p"}),
	}
	for name, ctx := range contexts {
		if err := Send(ctx, cli, Message{Template: DefaultTemplateATSInterviewScheduled, ProfileID: "cand-1"}); err != nil {
			t.Fatalf("%s: Send: %v", name, err)
		}
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if len(capture.tenant) != 2 {
		t.Fatalf("got %d sends, want 2", len(capture.tenant))
	}
	for i := range capture.tenant {
		if capture.tenant[i] != "stawicv-tenant" || capture.part[i] != "stawicv-partition" {
			t.Fatalf("send %d stamped %q/%q, want the product partition", i, capture.tenant[i], capture.part[i])
		}
	}
}

func TestFromPartition_RequiresBothIDs(t *testing.T) {
	raw := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, "http://unused")))
	for _, p := range []SenderPartition{{}, {TenantID: "t"}, {PartitionID: "p"}, {TenantID: " ", PartitionID: " "}} {
		if _, err := FromPartition(raw, p); !errors.Is(err, ErrSenderPartition) {
			t.Fatalf("FromPartition(%+v) err = %v, want ErrSenderPartition", p, err)
		}
	}
}
