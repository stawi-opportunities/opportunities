package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/servicecatalog"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/setup"
	"github.com/pitabwire/util"

	atsconfig "github.com/stawi-opportunities/opportunities/apps/ats/config"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/apps/calendar/gen/calendar/v1/calendarv1connect"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/calendarclient"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
)

func main() {
	const serviceName = "service_ats"
	ctx := context.Background()
	log := util.Log(ctx)

	cfg, err := oidcboot.Load[atsconfig.Config](ctx)
	if err != nil {
		// Never fall back to a zero Config: it drops envDefault values such as
		// AUTH_REQUIRE_JWT=true and would silently enable header auth.
		log.WithError(err).Fatal("ats: invalid configuration or OIDC discovery failed")
	}
	if cfg.Name() == "" {
		cfg.ServiceName = serviceName
	}
	applyLocalEnvOverrides(&cfg)

	ctx, svc := frame.NewServiceWithContext(
		ctx,
		frame.WithConfig(&cfg),
		// The outbox drain reads every tenant's rows (repository.SystemScope).
		frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)
	log = util.Log(ctx)

	migrationPath := cfg.MigrationPath
	if migrationPath == "" {
		migrationPath = "apps/ats/migrations/0001"
	}
	svc.Setup().RegisterFunc(setup.NameMigrate, func(mctx context.Context) error {
		return repository.Migrate(mctx, svc.DatastoreManager(), migrationPath)
	})

	// Setup Job: migrate + permission namespace registration, then exit.
	if frame.ShouldRunSetup(&cfg) {
		sd := handlers.ServiceDescriptor()
		svc.Init(ctx, frame.WithPermissionRegistration(sd))
		if setupErr := svc.RunSetupForProcess(ctx, &cfg); setupErr != nil {
			log.WithError(setupErr).Fatal("ats: setup plan failed")
		}
		log.Info("ats: setup plan complete (migrate + permissions) — exiting")
		return
	}

	opts, err := initRuntime(ctx, svc, &cfg)
	if err != nil {
		log.WithError(err).Fatal("ats: runtime init")
	}
	// Runtime: never register permissions or migrate.
	svc.Init(ctx, opts...)
	if err := svc.Run(ctx, ""); err != nil {
		log.WithError(err).Fatal("ats: could not run server")
	}
}

func applyLocalEnvOverrides(cfg *atsconfig.Config) {
	if v := os.Getenv("AUTH_REQUIRE_JWT"); v == "false" || v == "0" {
		cfg.AuthRequireJWT = false
	}
	if v := os.Getenv("ATS_MIGRATION_PATH"); v != "" {
		cfg.MigrationPath = v
	}
	if cfg.ServerPort == "" {
		if addr := os.Getenv("HTTP_ADDR"); len(addr) > 1 && addr[0] == ':' {
			cfg.ServerPort = addr[1:]
		} else {
			cfg.ServerPort = "8095"
		}
	}
}

func initRuntime(ctx context.Context, svc *frame.Service, cfg *atsconfig.Config) ([]frame.Option, error) {
	log := util.Log(ctx)
	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	if dbPool == nil {
		return nil, errors.New("ats: DATABASE_URL / datastore pool required (Postgres only)")
	}
	workMan := svc.WorkManager()

	projections := repository.NewJobProjectionRepository(ctx, dbPool, workMan)
	outbox := repository.NewOutboxRepository(ctx, dbPool, workMan)
	idem := repository.NewIdempotencyRepository(ctx, dbPool, workMan)

	// Matching talent: optional separate DB, else primary pool SQL (graceful empty).
	var matching business.MatchingTalent = business.EmptyTalent{}
	if matchDB, err := openOptionalSQL(ctx, cfg.MatchingDatabaseURL); err != nil {
		log.WithError(err).Warn("ats: matching DB open failed; talent shortlist empty")
	} else if matchDB != nil {
		matching = business.SQLMatchingTalent{DB: matchDB}
		log.Info("ats: matching talent via ATS_MATCHING_DATABASE_URL")
	} else if gdb := dbPool.DB(ctx, true); gdb != nil {
		if sqlDB, err := gdb.DB(); err == nil && sqlDB != nil {
			matching = business.SQLMatchingTalent{DB: sqlDB}
			log.Info("ats: matching talent via primary datastore (candidate_profiles when present)")
		}
	}

	if os.Getenv("ATS_PRODUCT_DATABASE_URL") != "" {
		log.Warn("ats: ATS_PRODUCT_DATABASE_URL is ignored; the product catalog dual-write was removed (its SQL never matched the product schema)")
	}
	publisher := business.ProjectionPublisher{Projections: projections}

	notifyClient, err := setupNotificationClient(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("ats: notification client: %w", err)
	}
	if notifyClient != nil {
		// Fail at boot, not on every email, when the sender partition
		// refuses this service or lacks the template.
		transient, perr := notify.ProbeSender(ctx, notifyClient,
			notify.OrDefault(cfg.MessageTemplateInterviewScheduled, notify.DefaultTemplateATSInterviewScheduled))
		switch {
		case perr != nil && transient:
			log.WithError(perr).Warn("ats: notification unreachable at boot; the outbox retries delivery")
		case perr != nil:
			return nil, fmt.Errorf("ats: notification sender: %w", perr)
		}
	}

	if cfg.CalendarServiceURI == "" {
		return nil, errors.New("ats: CALENDAR_SERVICE_URI is required (service_calendar is the only scheduling plane)")
	}
	calCli, cerr := setupCalendarClient(ctx, svc, cfg)
	if cerr != nil {
		return nil, fmt.Errorf("ats: calendar client: %w", cerr)
	}
	if calCli == nil {
		return nil, errors.New("ats: calendar client is nil")
	}
	interviewCal := &business.RemoteInterviewCalendar{Client: calCli}
	log.Info("ats: service_calendar required and wired for all interview scheduling")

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
		Matching:     matching,
		Publisher:    publisher,
		Billing:      business.LedgerBillingEmitter{Prefix: "result_hire"},
		Notify: business.NotificationNotifier{
			Outbox:      outbox,
			Notify:      notifyClient,
			Template:    cfg.MessageTemplateInterviewScheduled,
			SiteBaseURL: cfg.PublicSiteURL,
		},
		Calendar: interviewCal,
	})

	// Background outbox drain (email/ICS).
	poll := time.Duration(cfg.OutboxPollIntervalSeconds) * time.Second
	if poll <= 0 {
		poll = 15 * time.Second
	}
	worker := &business.OutboxWorker{
		Outbox:   outbox,
		Notify:   notifyClient,
		Template: cfg.MessageTemplateInterviewScheduled,
		Interval: poll,
	}
	// Frame owns the drain goroutine (one background consumer per service).
	outboxLoop := background.Loop{Name: "notification-outbox", Run: func(bgCtx context.Context) error {
		worker.Run(bgCtx)
		return nil
	}}

	allowDev := !cfg.AuthRequireJWT
	var authenticator security.Authenticator
	var authz security.Authorizer
	enforcePerms := false

	if cfg.AuthRequireJWT {
		sec := svc.SecurityManager()
		if sec == nil || sec.GetAuthenticator(ctx) == nil {
			return nil, errors.New("ats: OIDC authenticator required when AUTH_REQUIRE_JWT=true")
		}
		authenticator = sec.GetAuthenticator(ctx)
		authz = sec.GetAuthorizer(ctx)
		enforcePerms = os.Getenv("ATS_ENFORCE_PERMISSIONS") != "false" &&
			os.Getenv("ATS_ENFORCE_PERMISSIONS") != "0"
		if enforcePerms && authz == nil {
			log.Warn("ats: authorizer nil — function permissions disabled")
			enforcePerms = false
		}
	}

	mux, err := handlers.NewConnectMux(ctx, biz, handlers.ConnectOptions{
		Authenticator:      authenticator,
		Authorizer:         authz,
		AllowDevHeaders:    allowDev,
		EnforcePermissions: enforcePerms,
		Idempotency:        idem,
	})
	if err != nil {
		return nil, err
	}
	log.Info("ats: Connect API mounted (ats.v1.AtsService, namespace service_ats)")
	origins, err := httpmw.ParseOrigins(cfg.CORSAllowedOrigins)
	if err != nil {
		return nil, err
	}
	return []frame.Option{
		frame.WithHTTPHandler(httpmw.CORS(origins, mux)),
		background.Option(outboxLoop),
	}, nil
}

func setupCalendarClient(
	ctx context.Context,
	svc *frame.Service,
	cfg *atsconfig.Config,
) (calendarv1connect.CalendarServiceClient, error) {
	if cfg.CalendarServiceURI == "" {
		return nil, nil
	}
	// Direct: plain dial over Frame's HTTP client (local/dev, or explicitly
	// requested). With OAuth2 configured that client attaches the app's
	// token for its OAUTH2_REQUESTED_AUDIENCES, which must include /calendar.
	if cfg.CalendarDirect || !cfg.AuthRequireJWT {
		return calendarclient.NewDirectClient(svc.HTTPClientManager().Client(ctx), cfg.CalendarServiceURI), nil
	}
	cli, err := calendarclient.NewClient(ctx, cfg, cfg.CalendarServiceURI, cfg.CalendarServiceWorkloadAPITargetPath)
	if errors.Is(err, calendarclient.ErrNotInCatalog) {
		util.Log(ctx).Info("ats: service catalog has no calendar entry; dialling calendar with the Frame client (requested audiences must include /calendar)")
		return calendarclient.NewDirectClient(svc.HTTPClientManager().Client(ctx), cfg.CalendarServiceURI), nil
	}
	if err != nil {
		return nil, err
	}
	return cli, nil
}

func setupNotificationClient(
	ctx context.Context,
	cfg *atsconfig.Config,
) (notificationv1connect.NotificationServiceClient, error) {
	if cfg.NotificationServiceURI == "" {
		return nil, nil
	}
	// Without the sender partition mail goes out under the ATS service
	// account's own (root) partition, From the platform address instead of
	// hello@stawicv.com.
	sender := notify.SenderPartition{TenantID: cfg.NotificationSenderTenantID, PartitionID: cfg.NotificationSenderPartitionID}
	if err := notify.RequireSender(cfg.NotificationServiceURI, sender); err != nil {
		return nil, err
	}
	cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
		Endpoint:              cfg.NotificationServiceURI,
		WorkloadAPITargetPath: cfg.NotificationServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceNotification,
	}, notificationv1connect.NewNotificationServiceClient)
	if err != nil {
		return nil, err
	}
	return notify.FromPartition(cli, sender)
}

func openOptionalSQL(ctx context.Context, dsn string) (*sql.DB, error) {
	if dsn == "" {
		return nil, nil
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}
