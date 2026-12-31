package emailinsight

import (
	"context"

	mailboxv1 "github.com/antinvestor/service-mailbox/apps/default/gen/mailbox/v1"
)

// MailboxClient is the subset of mailbox.v1.MailboxService that Stawi CV uses.
// The generated Connect client satisfies it; tests use a small fake.
type MailboxClient interface {
	StartConnection(ctx context.Context, req *mailboxv1.StartConnectionRequest) (*mailboxv1.StartConnectionResponse, error)
	ConnectImap(ctx context.Context, req *mailboxv1.ConnectImapRequest) (*mailboxv1.ConnectImapResponse, error)
	UpdateImapCredentials(ctx context.Context, req *mailboxv1.UpdateImapCredentialsRequest) (*mailboxv1.UpdateImapCredentialsResponse, error)
	ListConnections(ctx context.Context, req *mailboxv1.ListConnectionsRequest) (*mailboxv1.ListConnectionsResponse, error)
	GetConnection(ctx context.Context, req *mailboxv1.GetConnectionRequest) (*mailboxv1.GetConnectionResponse, error)
	PauseConnection(ctx context.Context, req *mailboxv1.PauseConnectionRequest) (*mailboxv1.PauseConnectionResponse, error)
	ResumeConnection(ctx context.Context, req *mailboxv1.ResumeConnectionRequest) (*mailboxv1.ResumeConnectionResponse, error)
	DisconnectConnection(ctx context.Context, req *mailboxv1.DisconnectConnectionRequest) (*mailboxv1.DisconnectConnectionResponse, error)
	ListGrants(ctx context.Context, req *mailboxv1.ListGrantsRequest) (*mailboxv1.ListGrantsResponse, error)
	RevokeGrant(ctx context.Context, req *mailboxv1.RevokeGrantRequest) (*mailboxv1.RevokeGrantResponse, error)
	ListEvents(ctx context.Context, req *mailboxv1.ListEventsRequest) (*mailboxv1.ListEventsResponse, error)
	GetMessage(ctx context.Context, req *mailboxv1.GetMessageRequest) (*mailboxv1.GetMessageResponse, error)
	ExportProfileData(ctx context.Context, req *mailboxv1.ExportProfileDataRequest) (*mailboxv1.ExportProfileDataResponse, error)
	DeleteProfileData(ctx context.Context, req *mailboxv1.DeleteProfileDataRequest) (*mailboxv1.DeleteProfileDataResponse, error)
}
