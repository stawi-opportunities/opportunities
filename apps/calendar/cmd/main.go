package main

import (
	"context"
	"errors"
	"os"
	"time"
	// Embed the IANA tz database so availability demand timezones resolve
	// (e.g. Africa/Nairobi) whatever zoneinfo the runtime base image ships.
	_ "time/tzdata"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/setup"
	"github.com/pitabwire/util"

	calconfig "github.com/stawi-opportunities/opportunities/apps/calendar/config"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
)

func main() {
	const serviceName = "service_calendar"
	ctx := context.Background()
	log := util.Log(ctx)

	cfg, err := oidcboot.Load[calconfig.Config](ctx)
	if err != nil {
		// Never fall back to a zero Config: it drops envDefault values such as
		// AUTH_REQUIRE_JWT=true and would silently enable header auth.
		log.WithError(err).Fatal("calendar: invalid configuration or OIDC discovery failed")
	}
	if cfg.Name() == "" {
		cfg.ServiceName = serviceName
	}
	if v := os.Getenv("AUTH_REQUIRE_JWT"); v == "false" || v == "0" {
		cfg.AuthRequireJWT = false
	}
	if cfg.ServerPort == "" {
		if addr := os.Getenv("HTTP_ADDR"); len(addr) > 1 && addr[0] == ':' {
			cfg.ServerPort = addr[1:]
		} else {
			cfg.ServerPort = "8096"
		}
	}

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithConfig(&cfg),
		// The export outbox drain reads every tenant's rows (repository.SystemScope).
		frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)
	log = util.Log(ctx)

	migrationPath := cfg.MigrationPath
	if migrationPath == "" {
		migrationPath = "apps/calendar/migrations/0001"
	}
	svc.Setup().RegisterFunc(setup.NameMigrate, func(mctx context.Context) error {
		return repository.Migrate(mctx, svc.DatastoreManager(), migrationPath)
	})

	if frame.ShouldRunSetup(&cfg) {
		sd := handlers.ServiceDescriptor()
		svc.Init(ctx, frame.WithPermissionRegistration(sd))
		if setupErr := svc.RunSetupForProcess(ctx, &cfg); setupErr != nil {
			log.WithError(setupErr).Fatal("calendar: setup plan failed")
		}
		log.Info("calendar: setup complete (migrate + permissions) — exiting")
		return
	}

	opts, err := initRuntime(ctx, svc, &cfg)
	if err != nil {
		log.WithError(err).Fatal("calendar: runtime init")
	}
	svc.Init(ctx, opts...)
	if err := svc.Run(ctx, ""); err != nil {
		log.WithError(err).Fatal("calendar: could not run server")
	}
}

func initRuntime(ctx context.Context, svc *frame.Service, cfg *calconfig.Config) ([]frame.Option, error) {
	log := util.Log(ctx)
	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	if dbPool == nil {
		return nil, errors.New("calendar: DATABASE_URL / datastore pool required")
	}
	workMan := svc.WorkManager()

	// Frame's timed HTTP client for external calendar APIs. They are third
	// parties authenticated by each connection's own token, so the client
	// takes no service OAuth bearer.
	httpClient := svc.HTTPClientManager().Client(ctx, outbound.Options(business.ProviderHTTPTimeout)...)
	if httpClient == nil {
		return nil, errors.New("calendar: Frame HTTP client unavailable")
	}

	providers := business.ProviderRegistry{}
	// Live providers: Ready when env enabled (+ optional client id for OAuth products).
	// Access tokens live on ExternalConnection.credentials_json per connection.
	providers[models.ProviderGoogle] = business.GoogleCalendarProvider{
		HTTP:    httpClient,
		Enabled: cfg.GoogleCalendarEnabled,
	}
	providers[models.ProviderMicrosoft] = business.MicrosoftCalendarProvider{
		HTTP:    httpClient,
		Enabled: cfg.MicrosoftCalendarEnabled,
	}
	providers[models.ProviderCalDAV] = business.CalDAVProvider{
		HTTP:    httpClient,
		Enabled: cfg.CalDAVEnabled,
	}
	if cfg.EnableMemoryProvider {
		providers["memory"] = business.NewMemoryProvider()
		log.Info("calendar: memory external provider enabled")
	}
	if cfg.GoogleCalendarEnabled {
		log.Info("calendar: Google Calendar provider enabled")
	}
	if cfg.MicrosoftCalendarEnabled {
		log.Info("calendar: Microsoft Graph calendar provider enabled")
	}
	if cfg.CalDAVEnabled {
		log.Info("calendar: CalDAV provider enabled")
	}

	biz := business.NewService(business.Deps{
		Resources:    repository.NewResourceRepository(ctx, dbPool, workMan),
		Availability: repository.NewAvailabilityRepository(ctx, dbPool, workMan),
		Busy:         repository.NewBusyRepository(ctx, dbPool, workMan),
		Bookings:     repository.NewBookingRepository(ctx, dbPool, workMan),
		Lines:        repository.NewBookingLineRepository(ctx, dbPool, workMan),
		Connections:  repository.NewExternalConnectionRepository(ctx, dbPool, workMan),
		SyncOutbox:   repository.NewSyncOutboxRepository(ctx, dbPool, workMan),
		Providers:    providers,
	})

	poll := time.Duration(cfg.SyncPollSeconds) * time.Second
	if poll <= 0 {
		poll = 60 * time.Second
	}
	// Frame owns the sync goroutine (one background consumer per service).
	syncWorker := &business.SyncWorker{Service: biz, Interval: poll}
	syncLoop := background.Loop{Name: "calendar-sync", Run: func(bgCtx context.Context) error {
		syncWorker.Run(bgCtx)
		return nil
	}}

	allowDev := !cfg.AuthRequireJWT
	var authenticator security.Authenticator
	var authz security.Authorizer
	enforcePerms := false
	if cfg.AuthRequireJWT {
		sec := svc.SecurityManager()
		if sec == nil || sec.GetAuthenticator(ctx) == nil {
			return nil, errors.New("calendar: OIDC authenticator required when AUTH_REQUIRE_JWT=true")
		}
		authenticator = sec.GetAuthenticator(ctx)
		authz = sec.GetAuthorizer(ctx)
		enforcePerms = os.Getenv("CALENDAR_ENFORCE_PERMISSIONS") != "false" &&
			os.Getenv("CALENDAR_ENFORCE_PERMISSIONS") != "0"
		if enforcePerms && authz == nil {
			// Never serve with Keto silently off: a missing authorizer is a
			// configuration fault, not a reason to allow every call.
			return nil, errors.New("calendar: Keto authorizer required when AUTH_REQUIRE_JWT=true " +
				"(set CALENDAR_ENFORCE_PERMISSIONS=false only for a deliberate, temporary opt-out)")
		}
		if !enforcePerms {
			log.Warn("calendar: CALENDAR_ENFORCE_PERMISSIONS=false — function permissions are NOT enforced")
		}
	}

	mux, err := handlers.NewConnectMux(ctx, biz, handlers.ConnectOptions{
		Authenticator: authenticator, Authorizer: authz,
		AllowDevHeaders: allowDev, EnforcePermissions: enforcePerms,
	})
	if err != nil {
		return nil, err
	}
	log.Info("calendar: Connect API mounted (calendar.v1.CalendarService)")
	origins, err := httpmw.ParseOrigins(cfg.CORSAllowedOrigins)
	if err != nil {
		return nil, err
	}
	return []frame.Option{
		frame.WithHTTPHandler(httpmw.CORS(origins, mux)),
		background.Option(syncLoop),
	}, nil
}
