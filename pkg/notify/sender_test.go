package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/pitabwire/util"
)

// headerCapture records the tenancy headers of every call it serves.
type headerCapture struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu        sync.Mutex
	seen      map[string][2]string
	templates []string
	searchErr error
}

func (h *headerCapture) record(ctx context.Context, method string) {
	info, _ := connect.CallInfoForServerContext(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.seen == nil {
		h.seen = map[string][2]string{}
	}
	h.seen[method] = [2]string{info.RequestHeader().Get("X-Tenant-Id"), info.RequestHeader().Get("X-Partition-Id")}
}

func (h *headerCapture) Send(ctx context.Context, _ *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	h.record(ctx, "Send")
	return nil
}

func (h *headerCapture) Status(ctx context.Context, _ *commonv1.StatusRequest) (*commonv1.StatusResponse, error) {
	h.record(ctx, "Status")
	return &commonv1.StatusResponse{}, nil
}

func (h *headerCapture) StatusUpdate(ctx context.Context, _ *commonv1.StatusUpdateRequest) (*commonv1.StatusUpdateResponse, error) {
	h.record(ctx, "StatusUpdate")
	return &commonv1.StatusUpdateResponse{}, nil
}

func (h *headerCapture) TemplateSave(ctx context.Context, _ *notificationv1.TemplateSaveRequest) (*notificationv1.TemplateSaveResponse, error) {
	h.record(ctx, "TemplateSave")
	return &notificationv1.TemplateSaveResponse{}, nil
}

func (h *headerCapture) TemplateSearch(ctx context.Context, _ *notificationv1.TemplateSearchRequest, stream notificationv1connect.NotificationServiceTemplateSearchServerStream) error {
	h.record(ctx, "TemplateSearch")
	if h.searchErr != nil {
		return h.searchErr
	}
	var data []*notificationv1.Template
	for _, n := range h.templates {
		data = append(data, &notificationv1.Template{Name: n})
	}
	return stream.Send(&notificationv1.TemplateSearchResponse{Data: data})
}

type tenancy struct{ t, p string }

func (x tenancy) GetTenantID() string    { return x.t }
func (x tenancy) GetPartitionID() string { return x.p }
func (x tenancy) GetAccessID() string    { return "" }

var product = SenderPartition{TenantID: "stawicv-tenant", PartitionID: "stawicv-partition"}

// serve starts capture behind a Connect server and returns a client built
// the way production builds it (the common partition interceptor reads the
// context tenancy), wrapped in FromPartition.
func serve(t *testing.T, capture *headerCapture) notificationv1connect.NotificationServiceClient {
	t.Helper()
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	raw := notificationv1connect.NewNotificationServiceClient(connect.NewClient(
		connecthttp.NewTransport(srv.Client(), srv.URL),
		interceptors.NewPartitionInfoInterceptor("test"),
	))
	cli, err := FromPartition(raw, product)
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

// Product mail and its templates live in the product partition (whose
// support contact is the From address): every method is stamped with it,
// never with the employer's partition from the request context and never
// left without headers (the service account's root partition).
func TestFromPartition_EveryMethodRunsInTheProductPartition(t *testing.T) {
	capture := &headerCapture{templates: []string{"x"}}
	cli := serve(t, capture)
	contexts := map[string]context.Context{
		"background drain (no tenancy)": context.Background(),
		"employer request":              util.SetTenancy(context.Background(), tenancy{"employer-t", "employer-p"}),
	}
	for name, ctx := range contexts {
		t.Run(name, func(t *testing.T) {
			capture.mu.Lock()
			capture.seen = nil
			capture.mu.Unlock()
			if err := Send(ctx, cli, Message{Template: DefaultTemplateATSInterviewScheduled, ProfileID: "cand-1"}); err != nil {
				t.Fatalf("Send: %v", err)
			}
			if _, err := templateExists(ctx, cli, "x", "en"); err != nil {
				t.Fatalf("TemplateSearch: %v", err)
			}
			if _, err := cli.TemplateSave(ctx, &notificationv1.TemplateSaveRequest{Name: "x"}); err != nil {
				t.Fatalf("TemplateSave: %v", err)
			}
			if _, err := cli.Status(ctx, &commonv1.StatusRequest{Id: "n1"}); err != nil {
				t.Fatalf("Status: %v", err)
			}
			if _, err := cli.StatusUpdate(ctx, &commonv1.StatusUpdateRequest{Id: "n1"}); err != nil {
				t.Fatalf("StatusUpdate: %v", err)
			}
			capture.mu.Lock()
			defer capture.mu.Unlock()
			for _, m := range []string{"Send", "TemplateSearch", "TemplateSave", "Status", "StatusUpdate"} {
				got, ok := capture.seen[m]
				if !ok {
					t.Fatalf("%s was not called", m)
				}
				if got != [2]string{product.TenantID, product.PartitionID} {
					t.Fatalf("%s stamped %q/%q, want the product partition", m, got[0], got[1])
				}
			}
		})
	}
}

func TestFromPartition_RejectsMissingClientOrPartition(t *testing.T) {
	raw := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, "http://unused")))
	if _, err := FromPartition(nil, product); !errors.Is(err, ErrNilClient) {
		t.Fatalf("FromPartition(nil) err = %v, want ErrNilClient", err)
	}
	for _, p := range []SenderPartition{{}, {TenantID: "t"}, {PartitionID: "p"}, {TenantID: " ", PartitionID: " "}} {
		if _, err := FromPartition(raw, p); !errors.Is(err, ErrSenderPartition) {
			t.Fatalf("FromPartition(%+v) err = %v, want ErrSenderPartition", p, err)
		}
	}
}

func TestRequireSender(t *testing.T) {
	cases := []struct {
		name    string
		uri     string
		sender  SenderPartition
		wantErr bool
	}{
		{"no notification endpoint: nothing required", "", SenderPartition{}, false},
		{"endpoint and partition", "http://notification", product, false},
		{"endpoint without partition", "http://notification", SenderPartition{}, true},
		{"endpoint with tenant only", "http://notification", SenderPartition{TenantID: "t"}, true},
		{"endpoint with partition only", "http://notification", SenderPartition{PartitionID: "p"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := RequireSender(tc.uri, tc.sender)
			if tc.wantErr != (err != nil) {
				t.Fatalf("RequireSender err = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && !errors.Is(err, ErrSenderPartition) {
				t.Fatalf("err = %v, want ErrSenderPartition", err)
			}
		})
	}
}

func TestProbeSender(t *testing.T) {
	cases := []struct {
		name          string
		capture       *headerCapture
		wantErr       error
		wantTransient bool
	}{
		{"template present", &headerCapture{templates: []string{DefaultTemplateATSInterviewScheduled}}, nil, false},
		{"template missing", &headerCapture{templates: []string{"other"}}, ErrSenderNotReady, false},
		{"no grant on the partition", &headerCapture{searchErr: connect.NewError(connect.CodePermissionDenied, "denied")}, ErrSenderNotReady, false},
		{"notification down", &headerCapture{searchErr: connect.NewError(connect.CodeUnavailable, "down")}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cli := serve(t, tc.capture)
			transient, err := ProbeSender(context.Background(), cli, DefaultTemplateATSInterviewScheduled)
			if transient != tc.wantTransient {
				t.Fatalf("transient = %v, want %v (err %v)", transient, tc.wantTransient, err)
			}
			switch {
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			case tc.wantErr == nil && !tc.wantTransient && err != nil:
				t.Fatalf("err = %v, want nil", err)
			}
			if got := tc.capture.seen["TemplateSearch"]; got != [2]string{product.TenantID, product.PartitionID} {
				t.Fatalf("probe searched in %q/%q, want the product partition", got[0], got[1])
			}
		})
	}
}

// A bare email address or phone number is refused before anything is sent:
// service-notification accepts it and never delivers ("recipient contact id
// is empty"). A recipient without a profile is addressed by its contact.
func TestSend_RefusesABareAddress(t *testing.T) {
	capture := &recipientCapture{}
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	for _, m := range []Message{
		{Template: DefaultTemplateATSWorkspaceInvite, Email: "new@example.com"},
		{Template: DefaultTemplatePostIntakeLink, Phone: "+254712345678", Channel: "whatsapp"},
	} {
		if err := Send(context.Background(), cli, m); !errors.Is(err, ErrNoContact) {
			t.Fatalf("Send(%+v) = %v, want ErrNoContact", m, err)
		}
	}
	if capture.got != nil {
		t.Fatalf("nothing may be sent, got %+v", capture.got)
	}
	if err := Send(context.Background(), cli, Message{Template: "x"}); err == nil {
		t.Fatal("a message with no recipient must be refused")
	}
	if err := Send(context.Background(), cli, Message{Template: DefaultTemplateATSWorkspaceInvite, ContactID: "c-1", Email: "new@example.com"}); err != nil {
		t.Fatal(err)
	}
	if capture.got.GetContactId() != "c-1" || capture.got.GetDetail() != "" || capture.got.GetProfileId() != "" {
		t.Fatalf("recipient = %+v, want the contact id only", capture.got)
	}
}

// A reply to a message goes to the sender's contact on the channel it came
// in on.
func TestSend_ContactRecipientOnItsChannel(t *testing.T) {
	capture := &recipientCapture{}
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	if err := Send(context.Background(), cli, Message{
		Template: DefaultTemplatePostIntakeLink, ContactID: "c-phone", Channel: "whatsapp", Language: "sw",
	}); err != nil {
		t.Fatal(err)
	}
	if capture.got.GetContactId() != "c-phone" || capture.got.GetDetail() != "" || capture.got.GetProfileId() != "" {
		t.Fatalf("recipient = %+v, want the contact", capture.got)
	}
	if capture.typ != "whatsapp" || capture.lang != "sw" {
		t.Fatalf("type %q lang %q, want whatsapp sw", capture.typ, capture.lang)
	}
}

type recipientCapture struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	got       *commonv1.ContactLink
	typ, lang string
}

func (r *recipientCapture) Send(_ context.Context, req *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	r.got = req.GetData()[0].GetRecipient()
	r.typ, r.lang = req.GetData()[0].GetType(), req.GetData()[0].GetLanguage()
	return nil
}
