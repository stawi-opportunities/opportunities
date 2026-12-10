package preferences

import (
	"context"
	"fmt"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/connection/options"
	"github.com/antinvestor/common/v3/servicecatalog"
)

// profileTimeout bounds one service-profile call. A preference read sits
// on the checkout path and soft-fails, so it is short.
const profileTimeout = 5 * time.Second

// httpTimeout sets the client's HTTP timeout at construction.
type httpTimeout time.Duration

func (t httpTimeout) Apply(o *apis.DialSettings) {
	o.HTTPDialOpts = append(o.HTTPDialOpts, options.WithHTTPTimeout(time.Duration(t)))
}

// NewServiceStore dials service-profile at uri with this service's own
// service-account credentials (cfg's OAuth2 settings, the profile
// audience) and a short timeout. nil, nil for an empty uri.
func NewServiceStore(ctx context.Context, cfg any, uri string) (*Store, error) {
	if strings.TrimSpace(uri) == "" {
		return nil, nil
	}
	cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
		Endpoint:  uri,
		ServiceID: servicecatalog.ServiceProfile,
	}, profilev1connect.NewProfileServiceClient, httpTimeout(profileTimeout))
	if err != nil {
		return nil, fmt.Errorf("preferences: profile client: %w", err)
	}
	return NewStore(cli), nil
}
