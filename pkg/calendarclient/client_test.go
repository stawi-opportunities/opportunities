package calendarclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/servicecatalog"
	"github.com/pitabwire/util"

	calendarv1 "github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1"
	"github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1/calendarv1connect"
	"github.com/stawi-opportunities/opportunities/pkg/calendarclient"
)

func TestNewClient_NeverBorrowsAnotherServicesAudience(t *testing.T) {
	// The mesh client used to fall back to ServiceJobs when the catalog had
	// no calendar entry, requesting a /jobs token that calendar refuses.
	t.Setenv("CALENDAR_OAUTH_SERVICE_ID", "jobs")

	_, catalogErr := servicecatalog.DefinitionFor(servicecatalog.ServiceID(calendarclient.ServiceID))
	cli, err := calendarclient.NewClient(context.Background(), struct{}{}, "http://service-calendar.test", "")

	if catalogErr != nil {
		if !errors.Is(err, calendarclient.ErrNotInCatalog) {
			t.Fatalf("err = %v, want ErrNotInCatalog while the catalog lacks calendar", err)
		}
		if cli != nil {
			t.Fatal("no client may be returned without a calendar audience")
		}
	}
}

func TestNewClient_EmptyEndpoint(t *testing.T) {
	cli, err := calendarclient.NewClient(context.Background(), struct{}{}, "", "")
	if err != nil || cli != nil {
		t.Fatalf("empty endpoint: cli=%v err=%v, want nil, nil", cli, err)
	}
}

type captureCalendar struct {
	calendarv1connect.UnimplementedCalendarServiceHandler
	tenant, partition string
}

func (c *captureCalendar) GetResource(ctx context.Context, _ *calendarv1.GetResourceRequest) (*calendarv1.GetResourceResponse, error) {
	info, _ := connect.CallInfoForServerContext(ctx)
	c.tenant = info.RequestHeader().Get("X-Tenant-Id")
	c.partition = info.RequestHeader().Get("X-Partition-Id")
	return &calendarv1.GetResourceResponse{}, nil
}

type tenancy struct{ t, p string }

func (x tenancy) GetTenantID() string    { return x.t }
func (x tenancy) GetPartitionID() string { return x.p }
func (x tenancy) GetAccessID() string    { return "" }

// H10 regression: the direct client sent no tenancy headers, so every
// employer's calendar data landed in the ATS service account's partition.
func TestNewDirectClient_SendsTheContextTenancy(t *testing.T) {
	capture := &captureCalendar{}
	server := connect.NewServer()
	calendarv1connect.RegisterCalendarServiceHandler(server, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cli, err := calendarclient.NewDirectClient(srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := util.SetTenancy(context.Background(), tenancy{"employer-t", "employer-p"})
	if _, err := cli.GetResource(ctx, &calendarv1.GetResourceRequest{Id: "r1"}); err != nil {
		t.Fatal(err)
	}
	if capture.tenant != "employer-t" || capture.partition != "employer-p" {
		t.Fatalf("calendar saw tenancy %q/%q, want employer-t/employer-p", capture.tenant, capture.partition)
	}
}

func TestNewDirectClient_RequiresAnHTTPClient(t *testing.T) {
	if _, err := calendarclient.NewDirectClient(nil, "http://calendar"); !errors.Is(err, calendarclient.ErrNoHTTPClient) {
		t.Fatalf("err = %v, want ErrNoHTTPClient", err)
	}
}
