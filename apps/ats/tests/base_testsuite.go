package tests

import (
	"context"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"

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

	atsconfig "github.com/stawi-opportunities/opportunities/apps/ats/config"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// ATSBaseTestSuite boots Postgres via testcontainers (golang-patterns / testing-go).
type ATSBaseTestSuite struct {
	frametests.FrameBaseTestSuite
}

func initResources(_ context.Context) []definition.TestResource {
	return []definition.TestResource{
		testpostgres.NewWithOpts("service_ats", definition.WithUserName("test")),
	}
}

// SetupSuite starts shared containers once per suite.
func (s *ATSBaseTestSuite) SetupSuite() {
	s.InitResourceFunc = initResources
	s.FrameBaseTestSuite.SetupSuite()
}

// Deps holds wired business for a test.
type Deps struct {
	Svc         *business.Service
	Frame       *frame.Service
	Projections repository.JobProjectionRepository
	Outbox      repository.OutboxRepository
	Idempotency repository.IdempotencyRepository
}

// CreateService builds a Frame service against an isolated randomised Postgres DS.
func (s *ATSBaseTestSuite) CreateService(t *testing.T) (context.Context, *Deps) {
	t.Helper()
	return s.CreateServiceWithNotify(t, nil)
}

// CreateServiceWithNotify is CreateService with a notification client wired
// into the interview notifier, as cmd/main.go does in production.
func (s *ATSBaseTestSuite) CreateServiceWithNotify(
	t *testing.T,
	notifyClient notificationv1connect.NotificationServiceClient,
) (context.Context, *Deps) {
	t.Helper()
	return s.CreateServiceInMode(t, notifyClient, tenancy.ModeFailOpen)
}

// CreateServiceInMode is CreateServiceWithNotify under the given tenancy
// security mode.
func (s *ATSBaseTestSuite) CreateServiceInMode(
	t *testing.T,
	notifyClient notificationv1connect.NotificationServiceClient,
	mode tenancy.SecurityMode,
) (context.Context, *Deps) {
	t.Helper()
	ctx := t.Context()
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	t.Setenv("AUTH_REQUIRE_JWT", "false")

	cfg, err := config.FromEnv[atsconfig.Config]()
	if err != nil {
		cfg = atsconfig.Config{}
	}
	cfg.LogLevel = "error"
	cfg.RunServiceSecurely = false
	cfg.AuthRequireJWT = false
	cfg.ServerPort = ""
	cfg.ServiceName = "service_ats"
	cfg.MigrationPath = "../migrations/0001"

	depOpts := definition.NewDependancyOption("ats", "ats_", s.Resources())
	res := depOpts.ByIsDatabase(ctx)
	require.NotNil(t, res, "postgres test resource required")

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
		frame.WithName("ats tests"),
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

	projections := repository.NewJobProjectionRepository(ctx, dbPool, workMan)
	outbox := repository.NewOutboxRepository(ctx, dbPool, workMan)
	idem := repository.NewIdempotencyRepository(ctx, dbPool, workMan)

	biz := business.NewService(business.Deps{
		Jobs:         repository.NewJobRepository(ctx, dbPool, workMan),
		Applications: repository.NewApplicationRepository(ctx, dbPool, workMan),
		StageEvents:  repository.NewStageEventRepository(ctx, dbPool, workMan),
		Availability: repository.NewAvailabilityRepository(ctx, dbPool, workMan),
		Interviews:   repository.NewInterviewRepository(ctx, dbPool, workMan),
		Hires:        repository.NewHireOutcomeRepository(ctx, dbPool, workMan),
		Outbox:       outbox,
		AiRuns:       repository.NewAiRunRepository(ctx, dbPool, workMan),
		Projections:  projections,
		Idempotency:  idem,
		Matching:     business.EmptyTalent{},
		Publisher:    business.ProjectionPublisher{Projections: projections},
		Billing:      business.LedgerBillingEmitter{Prefix: "result_hire"},
		Notify:       business.NotificationNotifier{Outbox: outbox, Notify: notifyClient, RetryBase: time.Millisecond},
		// Calendar is required — use in-process fake that implements the same port as service_calendar.
		Calendar: NewFakeInterviewCalendar(),
	})

	return ctx, &Deps{
		Svc:         biz,
		Frame:       svc,
		Projections: projections,
		Outbox:      outbox,
		Idempotency: idem,
	}
}

// ClaimsContext returns a context with tenancy claims for a recruiter.
func ClaimsContext(ctx context.Context, tenant, partition, profile string) context.Context {
	c := &security.AuthenticationClaims{
		TenantID:    tenant,
		PartitionID: partition,
		ProfileID:   profile,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject: profile,
		},
	}
	return c.ClaimsToContext(ctx)
}

// Ensure suite embedding works with testify.
var _ suite.SetupAllSuite = (*ATSBaseTestSuite)(nil)
