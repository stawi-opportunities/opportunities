// Package calendarclient dials calendar.v1.CalendarService for product peers (ATS, etc.).
package calendarclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	apis "github.com/antinvestor/common/v2"
	"github.com/antinvestor/common/v2/connection"
	"github.com/antinvestor/common/v2/servicecatalog"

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

// NewDirectClient dials without OAuth mesh (local/dev or gateway that injects auth).
func NewDirectClient(httpClient connect.HTTPClient, baseURL string) calendarv1connect.CalendarServiceClient {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return calendarv1connect.NewCalendarServiceClient(httpClient, baseURL)
}
