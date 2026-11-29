package calendarclient_test

import (
	"context"
	"errors"
	"testing"

	"github.com/antinvestor/common/v3/servicecatalog"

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
