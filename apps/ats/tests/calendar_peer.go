package tests

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/rlstest"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	calconfig "github.com/stawi-opportunities/opportunities/apps/calendar/config"
	calbusiness "github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
	calhandlers "github.com/stawi-opportunities/opportunities/apps/calendar/service/handlers"
	calrepo "github.com/stawi-opportunities/opportunities/apps/calendar/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/calendarclient"
)

// The ATS service account as service_calendar sees it: an internal service
// whose own tenancy is the platform root.
const (
	atsServiceToken     = "ats-service-account-token"
	rootTenantID        = "root-tenant"
	rootPartitionID     = "root-partition"
	atsServiceProfileID = "sa-service-ats"
)

// serviceTokenAuthenticator stands in for OIDC verification in front of the
// real calendar Connect stack: the ATS service token authenticates as an
// internal service account of the root partition; anything else is refused.
type serviceTokenAuthenticator struct{}

func (serviceTokenAuthenticator) Authenticate(ctx context.Context, token string, _ ...security.AuthOption) (context.Context, error) {
	if token != atsServiceToken {
		return ctx, errors.New("unknown token")
	}
	c := &security.AuthenticationClaims{
		TenantID: rootTenantID, PartitionID: rootPartitionID, ProfileID: atsServiceProfileID,
		Ext:              map[string]any{"roles": []string{security.ConstantSystemInternalRole}},
		RegisteredClaims: jwt.RegisteredClaims{Subject: atsServiceProfileID},
	}
	return c.ClaimsToContext(ctx), nil
}

// bearer adds the ATS service token to every request (what Frame's OAuth2
// HTTP client does in production).
type bearer struct{ next http.RoundTripper }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+atsServiceToken)
	return b.next.RoundTrip(r)
}

// CalendarPeer is a real service_calendar (Postgres under fail-closed RLS,
// its Connect handlers behind Frame's authentication and tenancy
// interceptors) and the ATS port that dials it the way production does.
type CalendarPeer struct {
	Calendar business.InterviewCalendar
	Service  *calbusiness.Service
	DB       datastore.Manager
}

// StartCalendarPeer boots service_calendar on its own database of the
// suite's Postgres.
func (s *ATSBaseTestSuite) StartCalendarPeer(t *testing.T) *CalendarPeer {
	t.Helper()
	ctx := t.Context()
	dsn := s.RandomDatabase(t, "cal")

	cfg, err := config.FromEnv[calconfig.Config]()
	if err != nil {
		cfg = calconfig.Config{}
	}
	cfg.LogLevel = "error"
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""
	cfg.ServiceName = "service_calendar"
	cfg.DatabasePrimaryURL = []string{dsn}
	cfg.DatabaseReplicaURL = []string{dsn}
	require.NoError(t, rlstest.CreateRole(ctx, dsn))
	rls := rlstest.New()
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("calendar peer"),
		frame.WithConfig(&cfg),
		frame.WithTenancyProvider(rls),
		// Production's mode (cmd/main.go sets none: Frame's default). An
		// internal caller's claims carry Frame's tenancy skip, which a
		// secure mode refuses without a system principal, so calendar
		// cannot move to ModeHybrid while it serves S2S callers; its
		// queries filter by the employer tenancy from the X-Tenant-Id /
		// X-Partition-Id hint (EnrichTenancyClaims) instead.
		frame.WithTenancySecurityMode(tenancy.ModeFailOpen),
		frame.WithSystemPrincipalAllowGlobal(calrepo.SystemPrincipalService),
		frame.WithDatastore(),
		frametests.WithNoopDriver(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	require.NoError(t, calrepo.Migrate(ctx, svc.DatastoreManager(), "../../calendar/migrations/0001"))
	require.NoError(t, rlstest.GrantAll(ctx, dsn))
	rls.Enable()

	pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	wm := svc.WorkManager()
	biz := calbusiness.NewService(calbusiness.Deps{
		Resources:    calrepo.NewResourceRepository(ctx, pool, wm),
		Availability: calrepo.NewAvailabilityRepository(ctx, pool, wm),
		Busy:         calrepo.NewBusyRepository(ctx, pool, wm),
		Bookings:     calrepo.NewBookingRepository(ctx, pool, wm),
		Lines:        calrepo.NewBookingLineRepository(ctx, pool, wm),
		Connections:  calrepo.NewExternalConnectionRepository(ctx, pool, wm),
		SyncOutbox:   calrepo.NewSyncOutboxRepository(ctx, pool, wm),
	})
	mux, err := calhandlers.NewConnectMux(ctx, biz, calhandlers.ConnectOptions{Authenticator: serviceTokenAuthenticator{}})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cli, err := calendarclient.NewDirectClient(&http.Client{Transport: bearer{next: srv.Client().Transport}}, srv.URL)
	require.NoError(t, err)
	return &CalendarPeer{
		Calendar: &business.RemoteInterviewCalendar{Client: cli},
		Service:  biz, DB: svc.DatastoreManager(),
	}
}
