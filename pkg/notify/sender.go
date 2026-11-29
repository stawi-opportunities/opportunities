package notify

import (
	"context"
	"errors"
	"strings"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
)

// SenderPartition is the tenancy partition product mail is sent under.
//
// service-notification stamps a notification with its caller's partition
// and takes the email From address from that partition's
// support_contacts.email (and looks the template up there). A service
// account's own partition is the platform's (From hello@stawi.org), so
// product mail must name the product's partition: service-notification
// honours the X-Tenant-Id / X-Partition-Id headers from an internal
// service account, and the common partition interceptor sends them from
// the context tenancy this wrapper sets.
type SenderPartition struct {
	TenantID    string
	PartitionID string
}

// ErrSenderPartition means the product sender partition is not configured.
var ErrSenderPartition = errors.New("notify: sender tenant and partition are required")

// Validate reports whether both ids are set.
func (p SenderPartition) Validate() error {
	if strings.TrimSpace(p.TenantID) == "" || strings.TrimSpace(p.PartitionID) == "" {
		return ErrSenderPartition
	}
	return nil
}

func (p SenderPartition) GetTenantID() string    { return strings.TrimSpace(p.TenantID) }
func (p SenderPartition) GetPartitionID() string { return strings.TrimSpace(p.PartitionID) }
func (p SenderPartition) GetAccessID() string    { return "" }

// FromPartition wraps cli so Send, TemplateSearch and TemplateSave run in
// partition p, whatever tenancy the caller's context carries (an employer's
// request, or none in a background drain). The other methods pass through.
func FromPartition(cli notificationv1connect.NotificationServiceClient, p SenderPartition) (notificationv1connect.NotificationServiceClient, error) {
	if cli == nil {
		return nil, nil
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return partitionClient{NotificationServiceClient: cli, p: p}, nil
}

type partitionClient struct {
	notificationv1connect.NotificationServiceClient
	p SenderPartition
}

func (c partitionClient) ctx(ctx context.Context) context.Context { return util.SetTenancy(ctx, c.p) }

func (c partitionClient) Send(ctx context.Context, req *notificationv1.SendRequest) (notificationv1connect.NotificationServiceSendClientStream, error) {
	return c.NotificationServiceClient.Send(c.ctx(ctx), req)
}

func (c partitionClient) TemplateSearch(ctx context.Context, req *notificationv1.TemplateSearchRequest) (notificationv1connect.NotificationServiceTemplateSearchClientStream, error) {
	return c.NotificationServiceClient.TemplateSearch(c.ctx(ctx), req)
}

func (c partitionClient) TemplateSave(ctx context.Context, req *notificationv1.TemplateSaveRequest) (*notificationv1.TemplateSaveResponse, error) {
	return c.NotificationServiceClient.TemplateSave(c.ctx(ctx), req)
}
