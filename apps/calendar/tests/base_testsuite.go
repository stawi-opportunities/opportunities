package tests

import (
	"context"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/frametests/deps/testpostgres"
	"github.com/pitabwire/frame/v3/frametests/rlstest"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	calconfig "github.com/stawi-opportunities/opportunities/apps/calendar/config"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/repository"
)

type CalendarBaseTestSuite struct {
	frametests.FrameBaseTestSuite
}

func initResources(_ context.Context) []definition.TestResource {
	return []definition.TestResource{
		testpostgres.NewWithOpts("service_calendar", definition.WithUserName("test")),
	}
}

func (s *CalendarBaseTestSuite) SetupSuite() {
	s.InitResourceFunc = initResources
	s.FrameBaseTestSuite.SetupSuite()
}

type Deps struct {
	Svc    *business.Service
	Frame  *frame.Service
	Memory *business.MemoryProvider
	// SyncOutbox is the export outbox the service drains.
	SyncOutbox repository.SyncOutboxRepository
	// cfg is the service config, reused by OwnerDatastore.
	cfg calconfig.Config
}

// OwnerDatastore is a datastore manager on the test database as its owner,
// for schema-migration tests (the service's own pool runs as a plain role
// that cannot run DDL).
func (s *CalendarBaseTestSuite) OwnerDatastore(t *testing.T, deps *Deps) datastore.Manager {
	t.Helper()
	cfg := deps.cfg
	ctx, svc := frame.NewServiceWithContext(t.Context(),
		frame.WithName("calendar owner"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		frame.WithDatastore(),
		frametests.WithNoopDriver(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	return svc.DatastoreManager()
}

func (s *CalendarBaseTestSuite) CreateService(t *testing.T) (context.Context, *Deps) {
	t.Helper()
	return s.CreateServiceInMode(t, tenancy.ModeFailOpen)
}

// CreateServiceInMode is CreateService under the given tenancy security mode.
func (s *CalendarBaseTestSuite) CreateServiceInMode(t *testing.T, mode tenancy.SecurityMode) (context.Context, *Deps) {
	t.Helper()
	ctx := t.Context()
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	t.Setenv("AUTH_REQUIRE_JWT", "false")

	cfg, err := config.FromEnv[calconfig.Config]()
	if err != nil {
		cfg = calconfig.Config{}
	}
	cfg.LogLevel = "error"
	cfg.RunServiceSecurely = false
	cfg.AuthRequireJWT = false
	cfg.ServerPort = ""
	cfg.ServiceName = "service_calendar"
	cfg.MigrationPath = "../migrations/0001"

	depOpts := definition.NewDependancyOption("cal", "cal_", s.Resources())
	res := depOpts.ByIsDatabase(ctx)
	require.NotNil(t, res)

	testDS, cleanup, err := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err)
	t.Cleanup(func() { cleanup(ctx) })

	cfg.DatabasePrimaryURL = []string{testDS.String()}
	cfg.DatabaseReplicaURL = []string{testDS.String()}

	// The testcontainer user is a superuser, which bypasses RLS. rlstest
	// switches every application connection to a plain role after the
	// migration, so the fail-closed tenancy policy is enforced in tests.
	require.NoError(t, rlstest.CreateRole(ctx, testDS.String()))
	rls := rlstest.New()

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("calendar tests"),
		frame.WithConfig(&cfg),
		frame.WithTenancyProvider(rls),
		frame.WithTenancySecurityMode(mode),
		frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		frame.WithDatastore(),
		frametests.WithNoopDriver(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.MigrationPath))
	require.NoError(t, rlstest.GrantAll(ctx, testDS.String()))
	rls.Enable()

	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NotNil(t, dbPool)
	workMan := svc.WorkManager()

	mem := business.NewMemoryProvider()
	providers := business.ProviderRegistry{"memory": mem}

	syncOutbox := repository.NewSyncOutboxRepository(ctx, dbPool, workMan)
	biz := business.NewService(business.Deps{
		Resources:    repository.NewResourceRepository(ctx, dbPool, workMan),
		Availability: repository.NewAvailabilityRepository(ctx, dbPool, workMan),
		Busy:         repository.NewBusyRepository(ctx, dbPool, workMan),
		Bookings:     repository.NewBookingRepository(ctx, dbPool, workMan),
		Lines:        repository.NewBookingLineRepository(ctx, dbPool, workMan),
		Connections:  repository.NewExternalConnectionRepository(ctx, dbPool, workMan),
		SyncOutbox:   syncOutbox,
		Providers:    providers,
	})

	return ctx, &Deps{Svc: biz, Frame: svc, Memory: mem, SyncOutbox: syncOutbox, cfg: cfg}
}

func ClaimsContext(ctx context.Context, tenant, partition, profile string) context.Context {
	c := &security.AuthenticationClaims{
		TenantID: tenant, PartitionID: partition, ProfileID: profile,
		RegisteredClaims: jwt.RegisteredClaims{Subject: profile},
	}
	return c.ClaimsToContext(ctx)
}

var _ suite.SetupAllSuite = (*CalendarBaseTestSuite)(nil)
