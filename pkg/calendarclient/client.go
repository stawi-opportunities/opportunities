// Package calendarclient dials calendar.v1.CalendarService for product peers (ATS, etc.).
package calendarclient

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/antinvestor/common/v3/servicecatalog"

	"github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1/calendarv1connect"
)

// Service identity constants for platform registration.
const (
	ServiceID    = "calendar"
	AudiencePath = "/calendar"
	DefaultPort  = "8096"
)

// ErrNotInCatalog means the platform service catalog has no calendar entry,
// so the mesh client cannot derive the /calendar audience. Callers dial with
// NewDirectClient over Frame's authenticated HTTP client instead, which
// requests the app's configured OAUTH2 audiences (include /calendar).
var ErrNotInCatalog = errors.New("calendarclient: service catalog has no calendar entry")

// NewClient dials CalendarService through the platform connection stack
// with the catalog's calendar audience. It never borrows another service's
// identity: earlier versions fell back to ServiceJobs, whose /jobs token
// calendar refuses. Returns ErrNotInCatalog when the catalog lacks calendar.
func NewClient(
	ctx context.Context,
	cfg any,
	endpoint string,
	workloadAPITargetPath string,
) (calendarv1connect.CalendarServiceClient, error) {
	if endpoint == "" {
		return nil, nil
	}
	sid := servicecatalog.ServiceID(ServiceID)
	if _, err := servicecatalog.DefinitionFor(sid); err != nil {
		return nil, ErrNotInCatalog
	}
	cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
		Endpoint:              endpoint,
		WorkloadAPITargetPath: workloadAPITargetPath,
		ServiceID:             sid,
	}, calendarv1connect.NewCalendarServiceClient)
	if err != nil {
		return nil, fmt.Errorf("calendarclient: %w", err)
	}
	return cli, nil
}

// NewDirectClient dials calendar over httpClient (Frame's HTTP client,
// which attaches this app's OAuth2 token for its requested audiences) with
// the common partition interceptor, so a call made with tenancy in its
// context (util.SetTenancy) acts in that tenant and partition, exactly as
// the mesh client from NewClient does.
func NewDirectClient(httpClient connecthttp.HTTPClient, baseURL string) (calendarv1connect.CalendarServiceClient, error) {
	if httpClient == nil {
		return nil, ErrNoHTTPClient
	}
	if baseURL == "" {
		return nil, errors.New("calendarclient: endpoint required")
	}
	return calendarv1connect.NewCalendarServiceClient(connect.NewClient(
		connecthttp.NewTransport(httpClient, baseURL),
		interceptors.NewPartitionInfoInterceptor(ServiceID),
	)), nil
}

// ErrNoHTTPClient means NewDirectClient was given no HTTP client: callers
// pass Frame's (svc.HTTPClientManager().Client), never a bare default one.
var ErrNoHTTPClient = errors.New("calendarclient: an HTTP client is required")
