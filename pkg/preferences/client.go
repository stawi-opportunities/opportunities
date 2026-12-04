package preferences

import (
	"context"
	"time"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	frameclient "github.com/pitabwire/frame/v3/client"
)

// profileTimeout bounds one service-profile call. A preference read sits
// on the checkout path and soft-fails, so it is short.
const profileTimeout = 5 * time.Second

// NewStore dials service-profile at uri for self reads and writes: no
// service-account credentials and no tenancy headers on the client; each
// call carries the caller's own bearer token. nil for an empty uri.
func NewStore(ctx context.Context, uri string) *Store {
	if uri == "" {
		return nil
	}
	httpClient := frameclient.NewHTTPClient(ctx, frameclient.WithHTTPTimeout(profileTimeout), frameclient.WithHTTPNoAuth())
	cli := profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(httpClient, uri)))
	return &Store{Client: cli}
}
