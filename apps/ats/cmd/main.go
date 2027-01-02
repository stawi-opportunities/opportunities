package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	// The image may ship no zoneinfo: interview times are shown to seekers in
	// their country's zone (notify.LocalSlot).
	_ "time/tzdata"

	"buf.build/gen/go/antinvestor/files/connectrpc/go/v2/files/v1/filesv1connect"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/connection/options"
	"github.com/antinvestor/common/v3/servicecatalog"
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
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/calendarclient"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
	"github.com/stawi-opportunities/opportunities/pkg/queueurl"
	"github.com/stawi-opportunities/opportunities/pkg/services"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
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
	if err := httpmw.ValidateSharedSecret("ADMIN_SHARED_SECRET", cfg.AdminSharedSecret); err != nil {
		log.WithError(err).Fatal("ats: invalid admin shared secret")
	}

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
	if err := telemetry.InitATS(); err != nil {
		return nil, fmt.Errorf("ats: metrics: %w", err)
	}

	outbox := repository.NewOutboxRepository(ctx, dbPool, workMan)
	idem := repository.NewIdempotencyRepository(ctx, dbPool, workMan)

	// Suggested candidates: the consented talent pool in matching (S2S,
	// this app's token). No raw access to matching's database.
	var matching business.MatchingTalent = business.EmptyTalent{}
	var portfolios business.ApplicantPortfolios = business.EmptyPortfolios{}
	var catalog business.CatalogListings
	var standing business.EmployerStandingReader
	if cfg.MatchingServiceURI != "" {
		mc := business.MatchingClient{HTTP: svc.HTTPClientManager().Client(ctx), BaseURL: cfg.MatchingServiceURI}
		matching, portfolios, catalog, standing = mc, mc, mc, mc
		log.Info("ats: consented talent via opportunities-matching")
	} else {
		log.Warn("ats: MATCHING_SERVICE_URI unset — no suggested candidates; employer verification cannot pass without catalog standing")
	}
	for _, legacy := range []string{"ATS_MATCHING_DATABASE_URL", "ATS_PRODUCT_DATABASE_URL"} {
		if os.Getenv(legacy) != "" {
			log.Warn("ats: " + legacy + " is ignored (talent comes from matching's API; listings go through the catalog queue)")
		}
	}

	// Listing changes go to the catalog through the outbox and this queue.
	var listings business.ListingPublisher
	var queueOpts []frame.Option
	if u := strings.TrimSpace(cfg.EmployerListingQueueURL); u != "" {
		queueOpts = append(queueOpts, queueurl.RegisterPublisher(eventsv1.SubjectEmployerListing, u))
		listings = business.FrameListingPublisher{Svc: svc}
	} else if cfg.AuthRequireJWT {
		return nil, errors.New("ats: EMPLOYER_LISTING_QUEUE_URL is required: published jobs reach the public board through it")
	} else {
		log.Warn("ats: EMPLOYER_LISTING_QUEUE_URL unset — listing changes stay in the outbox")
	}

	// Application stage changes go to matching (and its outcome ledger)
	// through the stage outbox and this queue.
	var stages business.StagePublisher
	if u := strings.TrimSpace(cfg.ApplicationStageQueueURL); u != "" {
		queueOpts = append(queueOpts, queueurl.RegisterPublisher(eventsv1.SubjectApplicationStageChanged, u))
		stages = business.FrameApplicationStagePublisher{Svc: svc}
	} else {
		log.Warn("ats: APPLICATION_STAGE_QUEUE_URL unset — application stage changes stay in the outbox")
	}
	stageOutbox := repository.NewApplicationStageOutboxRepository(ctx, dbPool, workMan)

	notifyClient, err := setupNotificationClient(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("ats: notification client: %w", err)
	}
	// The job posting messages are saved in service-notification by the
	// opportunities-matching setup Job (notify.SyncCatalog), never here.
	// Recording their languages lets a send ask for Swahili only where the
	// template has it, renamed templates included.
	notify.RegisterTemplates(notify.IntakeCatalog(cfg.MessageTemplatePostIntakeLink, cfg.MessageTemplatePostIntakeHelp))
	notify.RegisterTemplates(notify.PostingCatalog(cfg.MessageTemplatePostIntakePay, cfg.MessageTemplatePostExpiring))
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
		// Messages addressed only to a profile never go to a phone channel
		// that cannot deliver (email instead). The ATS has no seeker
		// preferences and no service profile client, so it names the
		// channel and service-notification picks the profile's contact.
		notifyClient = notify.WithMessageChannels(notifyClient,
			notify.PhoneChannels{WhatsApp: cfg.NotifyWhatsAppLive, SMS: cfg.NotifySMSLive}, nil, nil,
			notify.TemplateChannels(notify.SyncCatalog(atsTemplates(cfg))))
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

	partitions, err := setupWorkspacePartitions(ctx, cfg)
	if err != nil {
		return nil, err
	}
	profileCli, err := setupProfileClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// The caller's verified contacts, and the contact a message to an email
	// address or phone number is sent to.
	filesCli, err := setupFilesClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var emails business.EmailVerifier
	var contacts business.ContactResolver
	var companies business.CompanyProfiles
	var hireProfiles business.HireProfileReader
	var logos business.CompanyLogos
	if profileCli != nil {
		profileEmails := business.ProfileEmails{Client: profileCli}
		emails = profileEmails
		hireProfiles = profileEmails
		contacts = business.ProfileContacts{Client: profileCli}
		companies = business.ProfileCompanies{Client: profileCli}
	}
	if filesCli != nil {
		logos = business.FilesCompanyLogos{
			Client: filesCli, PublicBaseURL: cfg.FilesPublicBaseURL,
			HTTP: business.NewCompanyLogoHTTPClient(),
		}
	}
	registry, err := workspaceRegistry(cfg)
	if err != nil {
		return nil, err
	}
	// Free job posts live in the registry partition (the Stawi CV
	// partition every Stawi CV user's token names); POSTS_ENABLED=false
	// turns posting off (GetPostingConfig then answers enabled=false).
	var posts repository.PostRepository
	if cfg.PostsEnabled {
		posts = repository.NewPostRepository(dbPool, registry)
	} else {
		log.Warn("ats: POSTS_ENABLED=false — free job posting is off")
	}
	// Job posts by WhatsApp/SMS: off unless POSTS_INTAKE_ENABLED and the rx
	// route's queue are set (service-notification owns the number).
	var drafts repository.PostDraftRepository
	var intakeOpts []frame.Option
	intakeURL := strings.TrimSpace(cfg.PostsIntakeQueueURL)
	switch {
	case !cfg.PostsIntakeEnabled:
	case posts == nil || intakeURL == "":
		log.Warn("ats: POSTS_INTAKE_ENABLED needs posting on and POSTS_INTAKE_QUEUE_URL; intake stays off")
	default:
		drafts = repository.NewPostDraftRepository(dbPool, registry)
	}
	// Paid posts: the hosted checkout (as the seeker products), with the
	// checkout ledger in this service's database.
	var postCheckout billing.Gateway
	var postLedger *billing.Store
	var postBilling billing.CollectionClient
	if posts != nil && strings.TrimSpace(cfg.CheckoutServiceURI) != "" {
		sqlDB, dbErr := dbPool.DB(ctx, false).DB()
		if dbErr != nil {
			return nil, fmt.Errorf("ats: posting ledger: %w", dbErr)
		}
		postLedger = billing.NewStore(sqlDB)
		billingTenant, billingPartition := cfg.BillingPartition()
		partition := billing.Partition{TenantID: billingTenant, PartitionID: billingPartition}
		var invoices billing.InvoiceCollector
		if uri := strings.TrimSpace(cfg.BillingInvoicesURI); uri != "" {
			if err := partition.Validate(); err != nil {
				return nil, fmt.Errorf("ats: BILLING_INVOICES_URI needs the billing partition: %w", err)
			}
			clients, err := services.NewBillingSubscriptionClients(ctx, cfg, uri)
			if err != nil {
				return nil, fmt.Errorf("ats: billing clients: %w", err)
			}
			cb, err := billing.NewConnectBilling(clients.Collection, clients.Billing, partition)
			if err != nil {
				return nil, fmt.Errorf("ats: billing clients: %w", err)
			}
			invoices, postBilling = cb, cb
			log.Info("ats: paid posts are invoiced in service-billing")
		}
		postCheckout = billing.NewPaymentGateway(nil, billing.GatewayOptions{
			// Posts are paid in the Stawi CV product partition, as seeker
			// payments are.
			Partition:             partition,
			PublicSiteURL:         cfg.PublicSiteURL,
			CheckoutServiceURI:    cfg.CheckoutServiceURI,
			CheckoutInternalToken: cfg.CheckoutInternalToken,
			CheckoutPublicBaseURL: cfg.CheckoutPublicBaseURL,
			Invoices:              invoices,
		})
		log.Info("ats: paid job posts through the hosted checkout")
	} else if posts != nil {
		log.Warn("ats: CHECKOUT_SERVICE_URI unset — only free posts can be posted")
	}
	if catalog == nil && posts != nil {
		log.Warn("ats: MATCHING_SERVICE_URI unset — free posts take no applications (their catalog state cannot be read)")
	}
	// Posts are priced in the same exchange rates as the seeker products:
	// the ones the matching service keeps.
	markets := billing.Markets{}
	if mmc := billing.NewHTTPMobileMoneyCapability(cfg.MobileMoneyCapabilityURL); mmc != nil {
		markets.MobileMoney = mmc
	}
	if base := strings.TrimRight(strings.TrimSpace(cfg.MatchingServiceURI), "/"); base != "" {
		markets.Rates = fx.NewHTTPReader(base + "/billing/rates")
	}
	biz := business.NewService(business.Deps{
		Markets:      markets,
		Catalog:      catalog,
		Posts:        posts,
		Drafts:       drafts,
		PostCheckout: postCheckout,
		PostLedger:   postLedger,
		PostBilling:  postBilling,
		PostLimits: repository.PostLimits{
			PerPosterPerDay: cfg.PostsPerPosterDaily, OpenPerPoster: cfg.PostsOpenMax, GlobalPerDay: cfg.PostsGlobalDaily,
		},
		Workspaces:        repository.NewWorkspaceRepository(dbPool, registry),
		Verifications:     repository.NewVerificationRepository(dbPool, registry),
		Standing:          standing,
		Partitions:        partitions,
		Emails:            emails,
		Companies:         companies,
		Logos:             logos,
		WorkspaceDailyCap: cfg.WorkspaceDailyCap,
		Jobs:              repository.NewJobRepository(ctx, dbPool, workMan),
		Applications:      repository.NewApplicationRepository(ctx, dbPool, workMan),
		StageEvents:       repository.NewStageEventRepository(ctx, dbPool, workMan),
		Availability:      repository.NewAvailabilityRepository(ctx, dbPool, workMan),
		Interviews:        repository.NewInterviewRepository(ctx, dbPool, workMan),
		Hires:             repository.NewHireOutcomeRepository(ctx, dbPool, workMan),
		Outbox:            outbox,
		AiRuns:            repository.NewAiRunRepository(ctx, dbPool, workMan),
		Idempotency:       idem,
		Matching:          matching,
		Portfolios:        portfolios,
		Billing:           business.LedgerBillingEmitter{Prefix: "result_hire"},
		Notify: business.NotificationNotifier{
			Outbox:              outbox,
			Notify:              notifyClient,
			Template:            cfg.MessageTemplateInterviewScheduled,
			ApplicationTemplate: cfg.MessageTemplateApplicationUpdated,
			InviteTemplate:      cfg.MessageTemplateWorkspaceInvite,
			SiteBaseURL:         cfg.PublicSiteURL,
		},
		Calendar:     interviewCal,
		HireProfiles: hireProfiles,
		SiteBaseURL:  cfg.PublicSiteURL,
	})

	if drafts != nil {
		intakeOpts = append(intakeOpts, frame.WithRegisterSubscriber(handlers.IntakeQueue, intakeURL, handlers.IntakeHandler{Service: biz, Partition: cfg.PostsIntakePartitionID}))
		if notifyClient == nil {
			log.Warn("ats: post intake on without NOTIFICATION_SERVICE_URI: replies wait in the outbox")
		}
		log.Info("ats: job posts by WhatsApp/SMS enabled")
	}

	// Outbox drain (notification email/ICS, listing changes and
	// seeker-visible stage changes). It runs as the Trustage-scheduled
	// POST /_admin/outbox/drain endpoint: one bounded pass per fire, with
	// leases and dedupe keys keeping overlapping runs safe. Immediate sends
	// on interview booking still happen inline.
	worker := &business.OutboxWorker{
		Outbox:               outbox,
		StageOutbox:          stageOutbox,
		Stages:               stages,
		Notify:               notifyClient,
		Template:             cfg.MessageTemplateInterviewScheduled,
		ApplicationTemplate:  cfg.MessageTemplateApplicationUpdated,
		InviteTemplate:       cfg.MessageTemplateWorkspaceInvite,
		ProposedTemplate:     cfg.MessageTemplateInterviewProposed,
		ApplicantTemplate:    cfg.MessageTemplateApplicantNew,
		IntakeLinkTemplate:   cfg.MessageTemplatePostIntakeLink,
		IntakeHelpTemplate:   cfg.MessageTemplatePostIntakeHelp,
		IntakePayTemplate:    cfg.MessageTemplatePostIntakePay,
		PostExpiringTemplate: cfg.MessageTemplatePostExpiring,
		Contacts:             contacts,
		Listings:             listings,
	}

	allowDev := !cfg.AuthRequireJWT
	var authenticator security.Authenticator
	if cfg.AuthRequireJWT {
		sec := svc.SecurityManager()
		if sec == nil || sec.GetAuthenticator(ctx) == nil {
			return nil, errors.New("ats: OIDC authenticator required when AUTH_REQUIRE_JWT=true")
		}
		authenticator = sec.GetAuthenticator(ctx)
	}
	// Authorization: workspace membership and role (handlers.WorkspaceInterceptor),
	// not Keto: a Hire user's token is for the Stawi CV partition, where they
	// hold no employer role; their role lives with the workspace.
	if v := os.Getenv("ATS_ENFORCE_PERMISSIONS"); v != "" {
		log.Warn("ats: ATS_ENFORCE_PERMISSIONS is ignored; workspace roles authorise employer RPCs")
	}

	// Admin routes (posting refunds, scheduled sweeps and outbox drain):
	// shared secret or admin-role JWT for operators, or a verified internal
	// service token from Trustage (service_name in ADMIN_SERVICE_CALLERS and
	// this app's audience). Fail closed when none is configured.
	adminAuth := &httpmw.AdminAuthConfig{
		Authenticator:   authenticator,
		SharedSecret:    cfg.AdminSharedSecret,
		ServiceCallers:  httpmw.ParseServiceCallers(cfg.AdminServiceCallers),
		ServiceAudience: cfg.GetResourceAudience(),
	}
	if authenticator == nil && cfg.AdminSharedSecret == "" {
		log.Warn("ats: /_admin/* has no authenticator and no ADMIN_SHARED_SECRET — admin routes reject all requests")
	}
	// Moderators may also revoke verified-employer badges; operators/admins
	// retain access to all ATS admin routes.
	adminAuth.Roles = []string{"admin", "moderator"}
	mux, err := handlers.NewConnectMux(ctx, biz, handlers.ConnectOptions{
		Authenticator:   authenticator,
		AllowDevHeaders: allowDev,
		Idempotency:     idem,
		Admin:           adminAuth,
		Outbox:          worker,
		// Tradeflow imports hired candidates into employee contracts.
		HireCallers:  httpmw.ParseServiceCallers(cfg.HireServiceCallers),
		HireAudience: cfg.GetResourceAudience(),
	})
	if err != nil {
		return nil, err
	}
	log.Info("ats: Connect API mounted (ats.v1.AtsService, namespace service_ats)")
	origins, err := httpmw.ParseOrigins(cfg.CORSAllowedOrigins)
	if err != nil {
		return nil, err
	}
	queueOpts = append(queueOpts, intakeOpts...)
	return append(queueOpts,
		frame.WithHTTPHandler(httpmw.CORS(origins, mux)),
	), nil
}

func setupCalendarClient(
	ctx context.Context,
	svc *frame.Service,
	cfg *atsconfig.Config,
) (calendarv1connect.CalendarServiceClient, error) {
	if cfg.CalendarServiceURI == "" {
		return nil, nil
	}
	// Direct: Frame's HTTP client (which attaches this app's OAuth2 token for
	// its requested audiences, /calendar included) plus the partition
	// interceptor, so each call acts in the employer's workspace. Used for
	// local/dev and while the service catalog has no calendar entry.
	httpClient := svc.HTTPClientManager().Client(ctx)
	if httpClient == nil {
		return nil, errors.New("ats: Frame HTTP client unavailable")
	}
	if cfg.CalendarDirect || !cfg.AuthRequireJWT {
		return calendarclient.NewDirectClient(httpClient, cfg.CalendarServiceURI)
	}
	cli, err := calendarclient.NewClient(ctx, cfg, cfg.CalendarServiceURI, cfg.CalendarServiceWorkloadAPITargetPath)
	if errors.Is(err, calendarclient.ErrNotInCatalog) {
		util.Log(ctx).Info("ats: service catalog has no calendar entry; dialling calendar with the Frame client (requested audiences must include /calendar)")
		return calendarclient.NewDirectClient(httpClient, cfg.CalendarServiceURI)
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

// setupWorkspacePartitions dials tenancy to create workspace partitions:
// children of the Stawi CV Hire container partition of HIRE_WORKSPACE_TENANT_ID (fixed by config,
// never chosen by a request). Required with JWT; local/dev without tenancy
// gets in-process partition ids.
func setupWorkspacePartitions(ctx context.Context, cfg *atsconfig.Config) (business.PartitionProvisioner, error) {
	if cfg.TenancyServiceURI == "" {
		if cfg.AuthRequireJWT {
			return nil, errors.New("ats: TENANCY_SERVICE_URI is required (employer workspaces are tenancy partitions)")
		}
		util.Log(ctx).Warn("ats: TENANCY_SERVICE_URI unset — dev workspaces get local partition ids")
		return business.LocalPartitions{TenantID: cfg.WorkspaceTenantID}, nil
	}
	if cfg.WorkspaceTenantID == "" || cfg.WorkspaceContainerPartitionID == "" {
		return nil, errors.New("ats: HIRE_WORKSPACE_TENANT_ID and HIRE_WORKSPACE_CONTAINER_PARTITION_ID are required with TENANCY_SERVICE_URI")
	}
	cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
		Endpoint:              cfg.TenancyServiceURI,
		WorkloadAPITargetPath: cfg.TenancyServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceTenancy,
	}, tenancyv1connect.NewTenancyServiceClient)
	if err != nil {
		return nil, fmt.Errorf("ats: tenancy client: %w", err)
	}
	return business.TenancyPartitions{
		Client: cli, TenantID: cfg.WorkspaceTenantID, ContainerID: cfg.WorkspaceContainerPartitionID,
	}, nil
}

// workspaceRegistry is the partition the workspace registry lives in (the
// Stawi CV partition of the workspace tenant).
func workspaceRegistry(cfg *atsconfig.Config) (repository.Registry, error) {
	reg := repository.Registry{TenantID: cfg.WorkspaceTenantID, PartitionID: cfg.WorkspaceRegistryPartitionID}
	if reg.TenantID == "" || reg.PartitionID == "" {
		if cfg.AuthRequireJWT {
			return reg, errors.New("ats: HIRE_WORKSPACE_TENANT_ID and HIRE_WORKSPACE_REGISTRY_PARTITION_ID are required")
		}
		return repository.Registry{TenantID: "dev-tenant", PartitionID: "dev-registry"}, nil
	}
	return reg, nil
}

// setupProfileClient dials service-profile for the caller's verified
// contacts and for message recipients' contacts. Required with JWT; without
// it (dev) invites cannot be accepted, and invites and intake replies to a
// bare address are retried (logged and counted) until the outbox gives up.
func setupProfileClient(ctx context.Context, cfg *atsconfig.Config) (profilev1connect.ProfileServiceClient, error) {
	if cfg.ProfileServiceURI == "" {
		if cfg.AuthRequireJWT {
			return nil, errors.New("ats: PROFILE_SERVICE_URI is required (an invite is accepted only by its addressee)")
		}
		util.Log(ctx).Warn("ats: PROFILE_SERVICE_URI unset — invites cannot be accepted or sent")
		return nil, nil
	}
	return newProfileClient(ctx, cfg, cfg.ProfileServiceURI)
}

// setupFilesClient dials service-files for company logo storage (public
// media). Required with JWT.
func setupFilesClient(ctx context.Context, cfg *atsconfig.Config) (filesv1connect.FilesServiceClient, error) {
	if cfg.FileServiceURI == "" {
		if cfg.AuthRequireJWT {
			return nil, errors.New("ats: FILE_SERVICE_URI is required (company logos are stored in the platform files service)")
		}
		util.Log(ctx).Warn("ats: FILE_SERVICE_URI unset — company logo uploads are unavailable")
		return nil, nil
	}
	cli, err := connection.NewServiceClient(ctx, cfg, apis.ServiceTarget{
		Endpoint:  cfg.FileServiceURI,
		ServiceID: servicecatalog.ServiceFiles,
	}, filesv1connect.NewFilesServiceClient, httpTimeout(profileTimeout))
	if err != nil {
		return nil, fmt.Errorf("ats: files client: %w", err)
	}
	return cli, nil
}

// newProfileClient dials service-profile at uri with this service's own
// credentials (authCfg's OAuth2 settings: the profile audience, its
// profile_view and contact_manage grant). A caller's app token has no
// profile audience, so it is never forwarded (see business.ProfileEmails).
func newProfileClient(ctx context.Context, authCfg any, uri string) (profilev1connect.ProfileServiceClient, error) {
	cli, err := connection.NewServiceClient(ctx, authCfg, apis.ServiceTarget{
		Endpoint:  uri,
		ServiceID: servicecatalog.ServiceProfile,
	}, profilev1connect.NewProfileServiceClient, httpTimeout(profileTimeout))
	if err != nil {
		return nil, fmt.Errorf("ats: profile client: %w", err)
	}
	return cli, nil
}

// profileTimeout bounds one service-profile call; the verified-contact read
// sits on workspace creation, invite acceptance and posting, the contact
// lookup on the outbox drain.
const profileTimeout = 15 * time.Second

// httpTimeout sets a service client's HTTP timeout at construction.
type httpTimeout time.Duration

func (t httpTimeout) Apply(o *apis.DialSettings) {
	o.HTTPDialOpts = append(o.HTTPDialOpts, options.WithHTTPTimeout(time.Duration(t)))
}

// atsTemplates is the ATS's message template names (config overrides
// included), for which channels each has text for.
func atsTemplates(cfg *atsconfig.Config) notify.Templates {
	return notify.Templates{
		ATSInterviewScheduled: cfg.MessageTemplateInterviewScheduled,
		ATSApplicationUpdated: cfg.MessageTemplateApplicationUpdated,
		ATSInterviewProposed:  cfg.MessageTemplateInterviewProposed,
		ATSApplicantNew:       cfg.MessageTemplateApplicantNew,
		ATSWorkspaceInvite:    cfg.MessageTemplateWorkspaceInvite,
		PostIntakeLink:        cfg.MessageTemplatePostIntakeLink,
		PostIntakeHelp:        cfg.MessageTemplatePostIntakeHelp,
		PostIntakePay:         cfg.MessageTemplatePostIntakePay,
		PostExpiring:          cfg.MessageTemplatePostExpiring,
	}
}
