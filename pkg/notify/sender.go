package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
)

// SenderPartition is the tenancy partition product mail is sent under.
//
// service-notification stamps a notification with its caller's partition
// and takes the email From address from that partition's
// support_contacts.email (and looks the template up there). A service
// account's own partition is the platform root (From hello@stawi.org), so
// product mail must name the product's partition: service-notification
// adopts the X-Tenant-Id / X-Partition-Id headers of an internal service
// account, and the common partition interceptor sends them from the
// context tenancy the FromPartition wrapper sets.
type SenderPartition struct {
	TenantID    string
	PartitionID string
}

// ErrSenderPartition means the product sender partition is not configured.
var ErrSenderPartition = errors.New("notify: sender tenant and partition are required")

// ErrNilClient means a nil notification client was passed.
var ErrNilClient = errors.New("notify: notification client is nil")

// Validate reports whether both ids are set.
func (p SenderPartition) Validate() error {
	if strings.TrimSpace(p.TenantID) == "" || strings.TrimSpace(p.PartitionID) == "" {
		return ErrSenderPartition
	}
	return nil
}

// RequireSender is the configuration rule both product services apply:
// with a notification endpoint configured (uri non-empty), the sender
// partition is required, so mail can never silently go out From the
// platform address.
func RequireSender(uri string, p SenderPartition) error {
	if strings.TrimSpace(uri) == "" {
		return nil
	}
	if err := p.Validate(); err != nil {
		return fmt.Errorf("NOTIFICATION_SENDER_TENANT_ID and NOTIFICATION_SENDER_PARTITION_ID "+
			"(the Stawi CV product partition) are required with NOTIFICATION_SERVICE_URI: %w", err)
	}
	return nil
}

func (p SenderPartition) GetTenantID() string    { return strings.TrimSpace(p.TenantID) }
func (p SenderPartition) GetPartitionID() string { return strings.TrimSpace(p.PartitionID) }
func (p SenderPartition) GetAccessID() string    { return "" }

// FromPartition wraps cli so every NotificationService method runs in
// partition p, whatever tenancy the caller's context carries (an
// employer's request, or none in a background drain): sends, releases,
// receives, searches, status reads and updates, and template searches and
// saves all see the same partition, so a status read finds the message a
// send created.
func FromPartition(cli notificationv1connect.NotificationServiceClient, p SenderPartition) (notificationv1connect.NotificationServiceClient, error) {
	if cli == nil {
		return nil, ErrNilClient
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return partitionClient{next: cli, p: p}, nil
}

type partitionClient struct {
	next notificationv1connect.NotificationServiceClient
	p    SenderPartition
}

var _ notificationv1connect.NotificationServiceClient = partitionClient{}

func (c partitionClient) ctx(ctx context.Context) context.Context { return util.SetTenancy(ctx, c.p) }

func (c partitionClient) Send(ctx context.Context, req *notificationv1.SendRequest) (notificationv1connect.NotificationServiceSendClientStream, error) {
	return c.next.Send(c.ctx(ctx), req)
}

func (c partitionClient) Release(ctx context.Context, req *notificationv1.ReleaseRequest) (notificationv1connect.NotificationServiceReleaseClientStream, error) {
	return c.next.Release(c.ctx(ctx), req)
}

func (c partitionClient) Receive(ctx context.Context, req *notificationv1.ReceiveRequest) (notificationv1connect.NotificationServiceReceiveClientStream, error) {
	return c.next.Receive(c.ctx(ctx), req)
}

func (c partitionClient) Search(ctx context.Context, req *commonv1.SearchRequest) (notificationv1connect.NotificationServiceSearchClientStream, error) {
	return c.next.Search(c.ctx(ctx), req)
}

func (c partitionClient) Status(ctx context.Context, req *commonv1.StatusRequest) (*commonv1.StatusResponse, error) {
	return c.next.Status(c.ctx(ctx), req)
}

func (c partitionClient) StatusUpdate(ctx context.Context, req *commonv1.StatusUpdateRequest) (*commonv1.StatusUpdateResponse, error) {
	return c.next.StatusUpdate(c.ctx(ctx), req)
}

func (c partitionClient) TemplateSearch(ctx context.Context, req *notificationv1.TemplateSearchRequest) (notificationv1connect.NotificationServiceTemplateSearchClientStream, error) {
	return c.next.TemplateSearch(c.ctx(ctx), req)
}

func (c partitionClient) TemplateSave(ctx context.Context, req *notificationv1.TemplateSaveRequest) (*notificationv1.TemplateSaveResponse, error) {
	return c.next.TemplateSave(c.ctx(ctx), req)
}

// ErrSenderNotReady means the sender partition cannot send product mail
// yet: the caller is refused there, or a required template is missing.
var ErrSenderNotReady = errors.New("notify: sender partition not ready")

// ProbeSender checks at boot that cli (a FromPartition client) can work in
// its partition: a TemplateSearch there must be allowed and find every
// template in required. A refusal (no grant on the partition, unknown
// partition) or a missing template is ErrSenderNotReady, so the service
// fails at boot instead of on every email. A notification outage
// (unavailable, timeout) is not a misconfiguration: it is returned as
// transient=true for the caller to log and carry on.
func ProbeSender(ctx context.Context, cli TemplateAdmin, required ...string) (transient bool, err error) {
	if cli == nil {
		return false, ErrNilClient
	}
	for _, name := range required {
		found, err := templateExists(ctx, cli, name, "en")
		if err != nil {
			switch connect.CodeOf(err) {
			case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeCanceled:
				return true, fmt.Errorf("notify: probe sender partition: %w", err)
			default:
				return false, fmt.Errorf("%w: template search refused: %w", ErrSenderNotReady, err)
			}
		}
		if !found {
			return false, fmt.Errorf("%w: template %s missing in the sender partition (run the matching setup Job first)", ErrSenderNotReady, name)
		}
	}
	return false, nil
}
