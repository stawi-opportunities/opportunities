package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

type captureNotificationService struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu  sync.Mutex
	got []*notificationv1.Notification
}

func (c *captureNotificationService) Send(
	_ context.Context,
	req *notificationv1.SendRequest,
	_ notificationv1connect.NotificationServiceSendServerStream,
) error {
	c.mu.Lock()
	c.got = append(c.got, req.GetData()...)
	c.mu.Unlock()
	return nil
}

func TestSend_ProfileStyleTemplateAndPayload(t *testing.T) {
	cap := &captureNotificationService{}
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, cap)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)

	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))
	err := Send(context.Background(), cli, Message{
		Template:  DefaultTemplateMatchesReady,
		ProfileID: "prof_1",
		Variables: map[string]any{
			"candidate_id": "cnd_1",
			"count":        float64(2),
			"code":         "123456",
		},
		Priority:    notificationv1.PRIORITY_HIGH,
		PrioritySet: true,
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	cap.mu.Lock()
	defer cap.mu.Unlock()
	if len(cap.got) != 1 {
		t.Fatalf("got %d notifications", len(cap.got))
	}
	n := cap.got[0]
	if n.GetTemplate() != DefaultTemplateMatchesReady {
		t.Fatalf("template=%q", n.GetTemplate())
	}
	if n.GetRecipient().GetProfileId() != "prof_1" {
		t.Fatalf("profile_id=%q", n.GetRecipient().GetProfileId())
	}
	if n.GetRecipient().GetProfileType() != "Profile" {
		t.Fatalf("profile_type=%q", n.GetRecipient().GetProfileType())
	}
	if !n.GetOutBound() || !n.GetAutoRelease() {
		t.Fatalf("outbound/autorelease not set")
	}
	if n.GetPayload() == nil || n.GetPayload().AsMap()["code"] != "123456" {
		t.Fatalf("payload=%v", n.GetPayload())
	}
	if n.GetPriority() != notificationv1.PRIORITY_HIGH {
		t.Fatalf("priority=%v", n.GetPriority())
	}
}

func TestSend_NilClientError(t *testing.T) {
	err := Send(context.Background(), nil, Message{Template: "t", ProfileID: "p"})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestSend_RequiresTemplateAndProfile(t *testing.T) {
	cap := &captureNotificationService{}
	hServer := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(hServer, cap)
	hMux := http.NewServeMux()
	connecthttp.Mount(hMux, hServer)
	srv := httptest.NewServer(hMux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

	if err := Send(context.Background(), cli, Message{ProfileID: "p"}); err == nil {
		t.Fatal("want template required")
	}
	if err := Send(context.Background(), cli, Message{Template: "t"}); err == nil {
		t.Fatal("want profile_id required")
	}
}

func TestOrDefault(t *testing.T) {
	if OrDefault("", "def") != "def" {
		t.Fatal()
	}
	if OrDefault("x", "def") != "x" {
		t.Fatal()
	}
}

type rejectingNotificationService struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	code connect.Code
}

func (r rejectingNotificationService) Send(
	context.Context, *notificationv1.SendRequest,
	notificationv1connect.NotificationServiceSendServerStream,
) error {
	return connect.NewError(r.code, "")
}

// A rejected server-streaming Send must surface as an error: the outcome only
// arrives through the stream, and callers (the ATS outbox) mark an intent
// delivered when Send returns nil.
func TestSend_ReturnsTheRejectionOfTheSendStream(t *testing.T) {
	codes := []connect.Code{
		connect.CodeUnauthenticated,
		connect.CodePermissionDenied,
		connect.CodeInvalidArgument,
		connect.CodeUnavailable,
	}
	for _, code := range codes {
		t.Run(code.String(), func(t *testing.T) {
			hServer := connect.NewServer()
			notificationv1connect.RegisterNotificationServiceHandler(hServer, rejectingNotificationService{code: code})
			hMux := http.NewServeMux()
			connecthttp.Mount(hMux, hServer)
			srv := httptest.NewServer(hMux)
			t.Cleanup(srv.Close)
			cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

			err := Send(context.Background(), cli, Message{Template: "t", ProfileID: "p"})
			if err == nil {
				t.Fatalf("Send returned nil for a %v rejection", code)
			}
			if got := connect.CodeOf(err); got != code {
				t.Fatalf("code = %v, want %v", got, code)
			}
		})
	}
}

type statusNotificationService struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	responses []*notificationv1.SendResponse
	gotIDs    []string
}

func (s *statusNotificationService) Send(
	_ context.Context,
	req *notificationv1.SendRequest,
	stream notificationv1connect.NotificationServiceSendServerStream,
) error {
	for _, n := range req.GetData() {
		s.gotIDs = append(s.gotIDs, n.GetId())
	}
	for _, r := range s.responses {
		if err := stream.Send(r); err != nil {
			return err
		}
	}
	return nil
}

// M1: service-notification reports each item's outcome inside the stream; an
// item it did not queue is a failed send even though the RPC succeeded.
func TestSend_ChecksEveryItemStatus(t *testing.T) {
	status := func(st commonv1.STATUS, state commonv1.STATE) *notificationv1.SendResponse {
		return &notificationv1.SendResponse{Data: []*commonv1.StatusResponse{{Id: "n1", Status: st, State: state}}}
	}
	cases := []struct {
		name      string
		responses []*notificationv1.SendResponse
		wantErr   bool
	}{
		{name: "queued", responses: []*notificationv1.SendResponse{status(commonv1.STATUS_QUEUED, commonv1.STATE_CREATED)}},
		{name: "successful", responses: []*notificationv1.SendResponse{status(commonv1.STATUS_SUCCESSFUL, commonv1.STATE_ACTIVE)}},
		{name: "failed item", responses: []*notificationv1.SendResponse{status(commonv1.STATUS_FAILED, commonv1.STATE_CREATED)}, wantErr: true},
		{name: "deleted item", responses: []*notificationv1.SendResponse{status(commonv1.STATUS_QUEUED, commonv1.STATE_DELETED)}, wantErr: true},
		{name: "failed item after an accepted one", responses: []*notificationv1.SendResponse{
			status(commonv1.STATUS_QUEUED, commonv1.STATE_CREATED), status(commonv1.STATUS_FAILED, commonv1.STATE_CREATED),
		}, wantErr: true},
		{name: "no response is not a failure", responses: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &statusNotificationService{responses: tc.responses}
			hServer := connect.NewServer()
			notificationv1connect.RegisterNotificationServiceHandler(hServer, svc)
			hMux := http.NewServeMux()
			connecthttp.Mount(hMux, hServer)
			srv := httptest.NewServer(hMux)
			t.Cleanup(srv.Close)
			cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

			err := Send(context.Background(), cli, Message{ID: "d4l1000000000000000a", Template: "t", ProfileID: "p"})
			if tc.wantErr && err == nil {
				t.Fatal("Send returned nil for a rejected item")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Send: %v", err)
			}
			if len(svc.gotIDs) != 1 || svc.gotIDs[0] != "d4l1000000000000000a" {
				t.Fatalf("notification ids = %v, want the caller's id", svc.gotIDs)
			}
		})
	}
}

// nilStreamClient returns neither a stream nor an error (a test double).
type nilStreamClient struct {
	notificationv1connect.NotificationServiceClient
}

func (nilStreamClient) Send(context.Context, *notificationv1.SendRequest) (notificationv1connect.NotificationServiceSendClientStream, error) {
	return notificationv1connect.NotificationServiceSendClientStream{}, nil
}

func TestSend_NilStreamDoesNotPanic(t *testing.T) {
	if err := Send(context.Background(), nilStreamClient{}, Message{Template: "t", ProfileID: "p"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
}
