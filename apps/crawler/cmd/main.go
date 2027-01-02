package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	// Embed the IANA tz database: the chainguard/static runtime image ships no
	// zoneinfo, and pdf_adverts profiles load their time_zone by name.
	_ "time/tzdata"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/setup"
	"github.com/pitabwire/util"
	"gorm.io/gorm"

	crawlerconfig "github.com/stawi-opportunities/opportunities/apps/crawler/config"
	"github.com/stawi-opportunities/opportunities/apps/crawler/service"
	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/analytics"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/definitions"
	"github.com/stawi-opportunities/opportunities/pkg/destination"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/normalize"
	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/redact"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
	"github.com/stawi-opportunities/opportunities/pkg/services"
	"github.com/stawi-opportunities/opportunities/pkg/setupmode"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
	"github.com/stawi-opportunities/opportunities/pkg/trustagedefs"
)

// syncTrustageWorkflows syncs the Trustage workflow definitions from the
// mounted ConfigMap. Rendering errors (unknown namespace, unresolved
// placeholder, bad auth mode) are configuration bugs and fail the setup Job
// rather than sync definitions that can never authenticate. Trustage outages
// are soft: per-source schedules fall back to the in-process overdue loop.
func syncTrustageWorkflows(ctx context.Context, cfg *crawlerconfig.CrawlerConfig) error {
	if cfg.TrustageURL == "" || cfg.TrustageWorkflowsDir == "" {
		return nil
	}
	log := util.Log(ctx)
	renderedDir, err := renderTrustageWorkflows(ctx, cfg)
	if err != nil {
		return fmt.Errorf("render trustage workflow definitions: %w", err)
	}
	defer func() {
		if rmErr := os.RemoveAll(renderedDir); rmErr != nil {
			log.WithError(rmErr).Warn("could not remove rendered workflow definitions")
		}
	}()
	trustageCli, err := services.NewTrustageWorkflowClient(ctx, cfg, cfg.TrustageURL)
	if err != nil {
		log.WithError(err).Warn("trustage workflow client init failed; continuing setup")
		return nil
	}
	if err := service.SyncWorkflowDefinitions(ctx, trustageCli, renderedDir); err != nil {
		log.WithError(err).Warn("trustage workflow sync failed; continuing setup")
	}
	return nil
}

// seedSources inserts the bundled seed sources that do not exist yet, with
// their stock recipes. Existing sources are never changed, so operator edits
// survive every release. The registry validates every seed's kinds: a typo
// fails the setup Job.
func seedSources(ctx context.Context, cfg *crawlerconfig.CrawlerConfig, dbFn func(context.Context, bool) *gorm.DB, reg *opportunity.Registry) error {
	// Without stock recipes the seeds still load; a later setup run attaches
	// recipes to sources that have never had one.
	recipes := repository.NewRecipeRepository(dbFn)
	if err := stock.LoadDefault(); err != nil {
		util.Log(ctx).WithError(err).Warn("stock recipes not loaded; seeding without recipes")
		recipes = nil
	}
	rep, err := seeds.LoadAndInsertWithRecipes(ctx, cfg.SeedsDir,
		repository.NewSourceRepository(dbFn), reg, recipes)
	if err != nil {
		return fmt.Errorf("seed sources (%d read): %w", rep.Entries, err)
	}
	util.Log(ctx).WithField("entries", rep.Entries).WithField("inserted", rep.Inserted).
		Info("seed sources loaded")
	retired, err := seeds.Retirements()
	if err != nil {
		return err
	}
	n, err := seeds.ApplyRetirements(ctx, repository.NewSeedRetirementRepository(dbFn), retired)
	if err != nil {
		return fmt.Errorf("retire replaced seed sources: %w", err)
	}
	util.Log(ctx).WithField("paused", n).Info("seed retirements applied")
	unretired, err := seeds.Unretirements()
	if err != nil {
		return err
	}
	n, err = seeds.ApplyUnretirements(ctx, repository.NewSeedRetirementRepository(dbFn), unretired)
	if err != nil {
		return fmt.Errorf("resume un-retired seed sources: %w", err)
	}
	util.Log(ctx).WithField("resumed", n).Info("seed un-retirements applied")
	// Data fixture: runs recorded complete and reconciles requested for
	// window-feed sources before window feeds were recognised.
	if _, _, err := jobqueue.NewProducer(dbFn, 0).WindowFeedFixture(ctx); err != nil {
		return fmt.Errorf("window-feed fixture: %w", err)
	}
	return nil
}

// retryGivenUpPeels runs the audited campaign returning listings the
// how-to-apply peel gave up on to its backlog (howtoapply.RetryCampaign).
// Without a catalog database or a valid config it is skipped, and a failure
// is logged, never returned: it is best effort and must not block a rollout.
func retryGivenUpPeels(ctx context.Context, cfg *crawlerconfig.CrawlerConfig, dbFn func(context.Context, bool) *gorm.DB, product, crawl *sql.DB) error {
	log := util.Log(ctx)
	if !cfg.HowToApplyRetryEnabled {
		log.Info("how-to-apply retry campaign: disabled")
		return nil
	}
	db, err := howtoapply.ResolveTargetDB(ctx, product, crawl)
	if err != nil {
		log.WithError(err).Warn("how-to-apply retry campaign: skipped, no catalog database")
		return nil
	}
	if strings.TrimSpace(cfg.HowToApplyRetryCampaign) == "" || cfg.HowToApplyRetryLimit <= 0 {
		log.WithField("campaign", cfg.HowToApplyRetryCampaign).WithField("limit", cfg.HowToApplyRetryLimit).
			Warn("how-to-apply retry campaign: skipped, needs a campaign name and a positive limit")
		return nil
	}
	rep, err := howtoapply.RetryCampaign{
		DB: db, Audit: adminaudit.NewRepository(dbFn),
		ID: cfg.HowToApplyRetryCampaign, Limit: cfg.HowToApplyRetryLimit,
	}.Run(ctx)
	if err != nil {
		// Best effort: the campaign is idempotent, so the next setup run
		// takes it up again; it never blocks a rollout.
		log.WithError(err).WithField("campaign", cfg.HowToApplyRetryCampaign).WithField("requeued", rep.Requeued).
			Error("how-to-apply retry campaign failed")
		return nil
	}
	log.WithField("campaign", cfg.HowToApplyRetryCampaign).WithField("requeued", rep.Requeued).
		WithField("by_reason", rep.ByReason).Info("how-to-apply retry campaign complete")
	return nil
}

// recoverAutoPausedSources runs the one-time audited recovery of sources the
// crawler paused on its own (service.AutoPauseRecovery), after the seeds are
// loaded. Off by default; AUTO_PAUSE_RECOVERY_ENABLED=true runs it.
func recoverAutoPausedSources(ctx context.Context, cfg *crawlerconfig.CrawlerConfig, dbFn func(context.Context, bool) *gorm.DB, loader *definitions.R2Loader) error {
	log := util.Log(ctx)
	if !cfg.AutoPauseRecoveryEnabled {
		log.Info("auto-pause recovery: disabled")
		return nil
	}
	pausedSeeds, err := seeds.PausedSeeds(cfg.SeedsDir)
	if err != nil {
		return err
	}
	dropped, err := seeds.DroppedBoards()
	if err != nil {
		return err
	}
	// The engines the runtime crawler registers (no requests are made).
	client := httpx.NewClientFromDoer(httpx.NewPublicClient(time.Duration(cfg.HTTPTimeoutSec)*time.Second), cfg.UserAgent)
	registry := service.BuildRegistry(ctx, client, loader, nil)
	recovery := &service.AutoPauseRecovery{
		DB:          dbFn,
		PausedSeeds: pausedSeeds,
		Dropped:     dropped,
		EngineRegistered: func(t domain.SourceType) bool {
			_, ok := registry.Get(t)
			return ok
		},
		Spacing: cfg.AutoPauseRecoverySpacing,
	}
	rep, err := recovery.Run(ctx)
	if err != nil {
		return fmt.Errorf("auto-pause recovery: %w", err)
	}
	log.WithField("candidates", rep.Candidates).WithField("resumed", rep.Total()).
		WithField("resumed_by_cause", rep.Resumed).WithField("left_paused", rep.Skipped).
		Info("auto-pause recovery complete")
	return nil
}

// releaseReviewedReconciles releases, once and audited, the parked reconciles
// an operator reviewed (pkg/jobqueue/released_reconciles.json).
func releaseReviewedReconciles(ctx context.Context, dbFn func(context.Context, bool) *gorm.DB) error {
	list, err := jobqueue.ReleasedReconciles()
	if err != nil {
		return err
	}
	n, err := service.ApplyReleasedReconciles(ctx, dbFn, list)
	if err != nil {
		return err
	}
	util.Log(ctx).WithField("listed", len(list)).WithField("released", n).Info("reviewed reconcile releases applied")
	return nil
}

func main() {
	ctx := context.Background()

	// Load configuration (embeds Frame's ConfigurationDefault). Use
	// util.Log here rather than panic(): it writes structured output
	// to the same log stream as the rest of the service, then exits
	// with Fatal semantics. A panic on startup works but produces a
	// goroutine trace in an otherwise-clean log view.
	cfg, err := oidcboot.Load[crawlerconfig.CrawlerConfig](ctx)
	if err != nil {
		util.Log(ctx).WithError(err).Fatal("crawler: config or OIDC discovery load failed")
	}
	if err := httpmw.ValidateSharedSecret("ADMIN_TOKEN", cfg.AdminToken); err != nil {
		util.Log(ctx).WithError(err).Fatal("crawler: invalid admin token")
	}

	// Frame opens its migration pool only for flags it knows; fold the
	// legacy DO_DATABASE_MIGRATE in first (see setupmode.PromoteLegacyMigrate).
	setupmode.PromoteLegacyMigrate(&cfg.ConfigurationDefault)

	// Build Frame options.
	opts := []frame.Option{
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
	}
	if dsn := strings.TrimSpace(cfg.ProductDatabaseURL); dsn != "" {
		opts = append(opts, frame.WithDatastoreConnectionWithName(productPoolName, dsn, false))
	}

	// Create the Frame service.
	ctx, svc := frame.NewServiceWithContext(ctx, opts...)

	log := util.Log(ctx)

	// Load the opportunity-kinds registry. Prefer the R2-backed
	// definitions loader (admin can edit kind YAMLs in the cluster);
	// fall back to the on-disk ConfigMap when R2 isn't configured so
	// dev/OSS deploys keep working.
	loader, err := definitions.NewR2LoaderFromEnv(ctx)
	if err != nil {
		log.WithError(err).Fatal("definitions: env config failed")
	}
	var reg *opportunity.Registry
	if loader != nil {
		if err := loader.Start(ctx); err != nil {
			log.WithError(err).Fatal("definitions: loader start failed")
		}
		reg, err = opportunity.LoadFromDefinitions(ctx, loader)
		if err != nil {
			log.WithError(err).Fatal("definitions: registry load failed")
		}
		log.WithField("kinds", reg.Known()).Info("opportunity registry: loaded from R2 definitions")
	} else {
		log.Warn("definitions: R2 not configured; falling back to OpportunityKindsDir")
		reg, err = opportunity.LoadFromDir(cfg.OpportunityKindsDir)
		if err != nil {
			log.WithError(err).Fatal("opportunity registry: load failed")
		}
		log.WithField("kinds", reg.Known()).Info("opportunity registry: loaded from disk")
	}

	// Initialize pipeline telemetry metrics. Frame has already configured the
	// global OTel provider, so this registers our custom instruments into it.
	if err := telemetry.Init(); err != nil {
		log.WithError(err).Warn("telemetry metrics init failed")
	}

	// Obtain the database pool.
	pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	dbFn := pool.DB

	// Setup Job only (argv setup/migrate, DO_SETUP, DO_MIGRATION, or legacy
	// DO_DATABASE_MIGRATE — see pkg/setupmode): schema, Trustage workflow
	// definitions and seed sources, then exit. GORM owns ordinary schema; the
	// few SQL files only enable database capabilities GORM cannot express.
	// Both steps carry well-known names, so the legacy migrate argv runs them
	// too.
	svc.Setup().RegisterFunc(setup.NameMigrate, func(sctx context.Context) error {
		return repository.Migrate(sctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath())
	})
	svc.Setup().RegisterFunc(setup.NameBootstrap, func(sctx context.Context) error {
		if err := syncTrustageWorkflows(sctx, &cfg); err != nil {
			return err
		}
		if err := seedSources(sctx, &cfg, dbFn, reg); err != nil {
			return err
		}
		if err := recoverAutoPausedSources(sctx, &cfg, dbFn, loader); err != nil {
			return err
		}
		if err := releaseReviewedReconciles(sctx, dbFn); err != nil {
			return err
		}
		return retryGivenUpPeels(sctx, &cfg, dbFn,
			sqlDBFromPool(sctx, svc.DatastoreManager().GetPool(sctx, productPoolName)), sqlDBFromPool(sctx, pool))
	})
	if setupmode.ShouldMigrate(&cfg) {
		if err := svc.RunSetupForProcess(ctx, &cfg); err != nil {
			log.WithError(err).Fatal("crawler: setup failed")
		}
		log.Info("crawler: setup complete")
		return
	}

	// Runtime crawl settings (admin UI): overrides in crawl_settings win over
	// env. Start-up-only knobs are overlaid on cfg now; live knobs are read
	// through the provider on every use and refreshed every 30s.
	settingsRepo := crawlsettings.NewRepository(dbFn)
	settings := crawlsettings.NewProvider(settingsRepo, crawlsettings.WithReport(crawlsettings.ComponentCrawler, settingsRepo))
	loadSettings(ctx, settings)
	applyRestartSettings(&cfg, settings)

	// Repositories.
	sourceRepo := repository.NewSourceRepository(dbFn)
	recipeRepo := repository.NewRecipeRepository(dbFn)
	// Recipe sample URLs come from opportunity_sources, which the split
	// deployment keeps in the product database (PRODUCT_DATABASE_URL).
	if productPool := svc.DatastoreManager().GetPool(ctx, productPoolName); productPool != nil {
		recipeRepo.WithProductDB(productPool.DB)
	}
	// Bundled stock recipes for common public API boards.
	if serr := stock.LoadDefault(); serr != nil {
		log.WithError(serr).Warn("stock recipes: not loaded (STOCK_RECIPES_DIR / definitions/stock-recipes)")
	} else {
		log.WithField("recipes", stock.Names()).Info("stock recipes loaded")
	}
	// HTTP client for connectors — stdlib client, no OAuth wrapping.
	// Frame's NewHTTPClient auto-attaches an OAuth2 token source when
	// OAUTH2_* env is configured, which sends Bearer headers to every
	// outbound request including public job-board URLs. Public sites
	// reject (or worse, accept) those tokens, and our own signer
	// endpoint correctly refuses to mint assertions for arbitrary
	// audiences (Hydra returns invalid_client). Use a plain stdlib
	// client; the connector retry/backoff loop in pkg/connectors/httpx
	// already provides resilience.
	// Public-only: crawl URLs come from scraped/third-party data, so the
	// client refuses loopback, private and metadata addresses (SSRF).
	httpDoer := httpx.NewPublicClient(time.Duration(cfg.HTTPTimeoutSec) * time.Second)
	// The owner-managed opt-out list: every fetch (and redirect hop) of a
	// site that asked us to stop is refused.
	optOuts := optout.NewProvider(optout.NewRepository(dbFn), 0)
	httpClient := httpx.NewClientFromDoer(httpDoer, cfg.UserAgent).
		WithUSAJobs(cfg.USAJobsAPIKey, cfg.USAJobsContactEmail).
		WithReliefWebAppName(cfg.ReliefWebAppName).
		WithOptOuts(optOuts)
	if cfg.HonourCrawlDelay {
		// Every host's robots.txt (cached per host) is read for its
		// Crawl-delay, which spaces the crawler's requests to it.
		httpClient.HonourCrawlDelay()
	}

	// AI extractor — OpenAI-compatible back-end.
	var extractor *extraction.Extractor
	infBase, infModel, infKey := extraction.ResolveInference(
		cfg.InferenceProvider, cfg.InferenceBaseURL, cfg.InferenceModel, cfg.InferenceAPIKey,
	)
	if infBase != "" {
		embBase, embModel, embKey := extraction.ResolveEmbedding(
			cfg.EmbeddingProvider, cfg.EmbeddingBaseURL, cfg.EmbeddingModel, cfg.EmbeddingAPIKey,
		)
		extractor = extraction.New(extraction.Config{
			BaseURL:             infBase,
			APIKey:              infKey,
			Model:               infModel,
			MaxOutputTokens:     cfg.InferenceMaxOutputTokens,
			ContextWindowTokens: cfg.InferenceContextTokens,
			ChatMaxConcurrency:  cfg.InferenceMaxConcurrency,
			ChatPriority:        cfg.InferencePriority,
			ChatPriorityEnabled: cfg.InferencePriorityEnabled,
			EmbeddingBaseURL:    embBase,
			EmbeddingAPIKey:     embKey,
			EmbeddingModel:      embModel,
			EmbeddingDimensions: cfg.EmbeddingDimensions,
			EmbeddingInputType:  cfg.EmbeddingInputType,
			RerankBaseURL:       cfg.RerankBaseURL,
			RerankAPIKey:        cfg.RerankAPIKey,
			RerankModel:         cfg.RerankModel,
			RerankDialect:       cfg.RerankDialect,
			Registry:            reg,
			// The inference back-end authenticates with INFERENCE_API_KEY,
			// not Hydra-issued JWTs, so the client carries no service bearer
			// (outbound.Options); the extractor retries 429/5xx itself, so
			// Frame does not retry underneath it.
			//
			// Its own timeout (InferenceTimeoutSec) — NOT the 20s page-fetch
			// httpDoer, which timed out every real extraction mid-generation.
			HTTPClient: svc.HTTPClientManager().Client(ctx,
				outbound.Options(time.Duration(cfg.InferenceTimeoutSec)*time.Second)...),
		})
		log.WithField("url", redact.URL(infBase)).WithField("model", infModel).
			WithField("max_concurrency", cfg.InferenceMaxConcurrency).
			WithField("how_to_apply_inline", cfg.HowToApplyInline).
			Info("AI extraction enabled")
	}
	// Only a non-nil extractor may become the how_to_apply peeler: a nil
	// *Extractor in the interface would read as configured.
	var howToApplyPeeler crawlaccept.HowToApplyPeeler
	if extractor != nil {
		howToApplyPeeler = extractor
	}

	// Connector registry.
	// One per-host limiter for the whole process: recipe crawls and the
	// paging API engines share it, so sources on one host never multiply
	// its request rate.
	hostLimiter := recipe.NewHostLimiter(cfg.CrawlHostInterval)
	registry := service.BuildRegistry(ctx, httpClient, loader, hostLimiter)
	log.Info("connectors: structured extracts only (APIs, schema.org JSON-LD, recipes, specs)")

	// Archive R2 client + raw_ref repository. Same R2 account token
	// as the public content bucket — Cloudflare R2 IAM scopes the
	// token to specific buckets, so the platform doesn't need to
	// manage two key sets. rawRefRepo tracks which variants reference
	// Analytics client — batches events to OpenObserve. Nil when
	// ANALYTICS_BASE_URL is unset; all call sites handle the no-op.
	analyticsClient := analytics.New(analytics.Config{
		BaseURL:    cfg.AnalyticsBaseURL,
		Org:        cfg.AnalyticsOrg,
		Username:   cfg.AnalyticsUsername,
		Password:   cfg.AnalyticsPassword,
		HTTPClient: svc.HTTPClientManager().Client(ctx),
	})
	if analyticsClient != nil {
		svc.AddCleanupMethod(func(ctx context.Context) { _ = analyticsClient.Close(ctx) })
	}

	// ── Phase 4 event handlers ──────────────────────────────────────
	//
	// Three internal subscriptions. Frame gives each its own consumer
	// group so a slow reconciliation never back-pressures the fetch path.
	//
	//   crawl.requests.v1       → CrawlRequestHandler (fetch + archive + extract + emit)
	//   crawl.page.completed.v1 → PageCompletedHandler (self-consumed; cursor + health)
	//   sources.discovered.v1   → SourceDiscoveredHandler (self-consumed; upsert)
	// Bundled-gazetteer geocoder. Singleton — parses ~300 rows once at
	// boot and reads concurrently thereafter. The Normalizer wraps it
	// so AnchorLocation gets Lat/Lon enriched on every variant whose
	// LLM-extracted city is recognised.
	geocoder := geocode.New()
	normalizer := normalize.New(geocoder)

	// crawl_jobs audit ledger. Writes propagate errors
	// (unlike VariantStore) — the ledger is the source of truth for
	// what the pipeline ever attempted, so a Postgres outage MUST fail
	// the crawl rather than silently diverge.
	crawlRepo := repository.NewCrawlRepository(dbFn)

	// crawl_runs state machine — the durable per-source resume state behind
	// bounded-slice crawling. Drives single-flight, the per-slice lease, and
	// the cursor that lets a millions-of-jobs board resume instead of
	// restarting. Supersedes the old crawl_checkpoints store.
	crawlRunRepo := repository.NewCrawlRunRepository(dbFn)

	// URL frontier (D2) — discovered URLs from frontier-enabled
	// sources land here; apps/frontier-worker pulls + fetches them.
	// OnEnqueue wires the wake-up event so workers don't idle when
	// new URLs land. Best-effort emit — a missed event still drains
	// via the worker's heartbeat ticker.
	urlFrontier := frontier.NewPostgresFrontier(dbFn)
	urlFrontier.OnEnqueue = func(emitCtx context.Context, u frontier.URL) {
		evtMgr := svc.EventsManager()
		if evtMgr == nil {
			return
		}
		env := eventsv1.NewEnvelope(eventsv1.TopicURLEnqueued, eventsv1.URLEnqueuedV1{
			URLID:        u.URLID,
			CanonicalURL: u.CanonicalURL,
			Host:         u.Host,
			SourceID:     u.SourceID,
			Priority:     u.Priority,
			DiscoveredAt: u.EnqueuedAt,
		})
		if err := evtMgr.Emit(emitCtx, eventsv1.TopicURLEnqueued, env); err != nil {
			util.Log(emitCtx).WithError(err).WithField("url_id", u.URLID).
				Warn("crawler: frontier enqueue wake-up emit failed")
		}
	}

	runLeaseTTLSec, leaseClamped := cfg.EffectiveRunLeaseTTLSec()
	if leaseClamped {
		log.WithField("configured", cfg.CrawlRunLeaseTTLSec).WithField("slice_max_seconds", cfg.CrawlSliceMaxSeconds).
			WithField("effective", runLeaseTTLSec).
			Warn("crawler: CRAWL_RUN_LEASE_TTL_SEC is shorter than a slice; raised so the watchdog never reclaims a live slice")
	}

	ingestQueue := jobqueue.NewProducer(dbFn, cfg.IngestMaxPending)
	crawlAdmitter := jobqueue.NewCapacityAdmitter(ingestQueue, cfg.IngestMaxPending, cfg.IngestMaxOldestAge, nil)

	crawlReqH := service.NewCrawlRequestHandler(service.CrawlRequestDeps{
		Svc:                 svc,
		IngestQueue:         ingestQueue,
		Reconciler:          ingestQueue,
		Unobserved:          ingestQueue,
		Sources:             sourceRepo,
		StatusSetter:        sourceRepo,
		Registry:            registry,
		Kinds:               reg,
		Normalizer:          normalizer,
		HowToApply:          howToApplyPeeler, // nil when INFERENCE_* unset — peel skipped
		HowToApplyInline:    cfg.HowToApplyInline,
		PageFetcher:         httpClient,
		CrawlRepo:           crawlRepo,
		RunRepo:             crawlRunRepo,
		Admitter:            crawlAdmitter,
		SliceMaxPages:       cfg.CrawlSliceMaxPages,
		SliceMaxPagesFn:     liveInt(settings, crawlsettings.KeyCrawlSliceMaxPages),
		SliceMaxSeconds:     cfg.CrawlSliceMaxSeconds,
		RunLeaseTTLSec:      runLeaseTTLSec,
		RunStuckMaxAttempts: cfg.CrawlRunStuckMaxAttempts,
		IngestMaxPending:    cfg.IngestMaxPending,
		IngestMaxOldestAge:  cfg.IngestMaxOldestAge,
		Frontier:            urlFrontier,
		RecipeRepo:          recipeRepo,
		RecipeEnabled:       cfg.RecipeEnabled,
		HostLimiter:         hostLimiter,
	})
	pageDoneH := service.NewPageCompletedHandler(sourceRepo)
	pageDoneH.MassFailurePercent = cfg.CrawlMassFailurePercent
	pageDoneH.MassFailureWindow = cfg.CrawlMassFailureWindow
	pageDoneH.MassFailureMinSources = cfg.CrawlMassFailureMinSources
	// Drift-triggered recipe regeneration: when a recipe-driven source's
	// reject rate crosses the threshold, the page-completed handler emits
	// recipe.regenerate.v1 so the generator re-synthesises off fresh pages.
	// Only wired when recipe generation is enabled.
	if cfg.RecipeEnabled {
		pageDoneH.RegenRejectRate = cfg.RecipeRegenRejectRate
		pageDoneH.RegenMinPages = cfg.RecipeRegenMinPages
		pageDoneH.EmitRegenerate = func(emitCtx context.Context, sourceID, reason string) {
			evtMgr := svc.EventsManager()
			if evtMgr == nil {
				return
			}
			env := eventsv1.NewEnvelope(eventsv1.TopicRecipeRegenerate, eventsv1.RecipeRegenerateV1{SourceID: sourceID})
			if err := evtMgr.Emit(emitCtx, eventsv1.TopicRecipeRegenerate, env); err != nil {
				util.Log(emitCtx).WithError(err).WithField("source_id", sourceID).
					WithField("reason", reason).Warn("recipe: drift regenerate emit failed")
			}
		}
	}
	srcDiscH := service.NewSourceDiscoveredHandler(sourceRepo, reg).WithOptOuts(optOuts)

	// The crawler subscribes to svc.opportunities.events.> (catch-all)
	// but only handles three topics. Frame v1.97.3 loose-mode acks-and-
	// skips every other topic on the shared stream — replaces the
	// per-topic NoopHandler block that used to live here and prevents
	// the "permanent NATS retry storm" wedge from a bare strict-mode
	// catch-all.
	//
	// definitions.changed.v1 — invalidates the loader cache and live-
	// rebuilds the kind registry so admin edits propagate within
	// seconds (vs. the 5-min refresh tick).
	handlers := []events.EventI{crawlReqH, pageDoneH, srcDiscH}
	if loader != nil {
		rebuild := func(ctx context.Context) error {
			fresh, err := opportunity.LoadFromDefinitions(ctx, loader)
			if err != nil {
				return err
			}
			reg.Replace(fresh)
			return nil
		}
		handlers = append(handlers, definitions.NewBroadcastConsumer(loader, rebuild))
		log.WithField("topic", eventsv1.TopicDefinitionsChanged).Info("definitions: broadcast consumer wired")
	}

	// Recipe generate/regenerate handlers. Only wired when RECIPE_ENABLED
	// and an AI extractor is configured — the Generator needs an LLM seam
	// (extractor.Complete) to synthesise recipes. The two handlers consume
	// recipe.generate.v1 / recipe.regenerate.v1 and run the
	// Generator → Validator → Store pipeline, activating on a pass-rate gate.
	if cfg.RecipeEnabled && extractor != nil {
		recipeGen := recipe.NewGenerator(extractor, recipe.NewHTTPFetcher(httpClient), reg, cfg.RecipeMaxGenAttempts)
		recipeGen.SetPassThreshold(cfg.RecipePassThreshold)
		recipeDeps := service.RecipeHandlerDeps{
			Sources: sourceRepo, Recipes: recipeRepo, Generator: recipeGen, Registry: reg,
			Fetcher: recipe.NewHTTPFetcher(httpClient), Flagger: sourceRepo,
			Samples: recipeRepo, SampleCount: cfg.RecipeSampleCount, Model: cfg.InferenceModel,
			PassThreshold: cfg.RecipePassThreshold,
		}
		handlers = append(handlers,
			service.NewRecipeGenerateHandler(recipeDeps),
			service.NewRecipeRegenerateHandler(recipeDeps),
		)
		log.WithField("topics", []string{eventsv1.TopicRecipeGenerate, eventsv1.TopicRecipeRegenerate}).
			Info("recipe: generate/regenerate handlers wired")
	}
	// Per-source Trustage schedule sync (the model that replaces the central
	// scheduler tick). When enabled + a TrustageURL is set, source lifecycle
	// mutations emit sources.scheduling.changed.v1 and the
	// SourceSchedulingHandler creates/archives the per-source crawl schedule to
	// match the source's live status; a boot reconcile + the
	// POST /admin/sources/schedules/reconcile backstop heal drift.
	var scheduleClient service.WorkflowClient
	scheduleTarget, targetErr := resolveScheduleTarget(&cfg)
	if cfg.SourceSchedulesEnabled && cfg.TrustageURL != "" && targetErr != nil {
		log.WithError(targetErr).Error("source-schedules: cannot build per-source schedules; per-source schedules disabled")
	}
	if cfg.SourceSchedulesEnabled && cfg.TrustageURL != "" && targetErr == nil {
		if cli, cliErr := services.NewTrustageWorkflowClient(ctx, &cfg, cfg.TrustageURL); cliErr != nil {
			log.WithError(cliErr).Error("source-schedules: trustage client init failed; per-source schedules disabled")
		} else {
			scheduleClient = cli
			log.Info("source-schedules: per-source Trustage scheduling enabled")
		}
	}
	// The scheduling handler is the consumer side of the event the admin
	// handlers emit: it re-derives the desired schedule from the source's live
	// status. Only wired when scheduling is on (scheduleClient != nil).
	if scheduleClient != nil {
		handlers = append(handlers,
			service.NewSourceSchedulingHandler(scheduleClient, sourceRepo, scheduleTarget))
		log.WithField("topic", eventsv1.TopicSourceSchedulingChanged).
			Info("source-schedules: scheduling-changed handler wired")
	}

	svc.Init(ctx,
		frame.WithRegisterEvents(handlers...),
	)
	if mgr := svc.EventsManager(); mgr != nil {
		mgr.SetStrict(false)
	}

	// Build admin HTTP mux. Frame mounts this at "/" via WithHTTPHandler.
	adminMux := http.NewServeMux()

	// Auth: shared secret (Trustage / machine) and/or JWT via Frame authenticator.
	// RequireAdmin accepts X-Admin-Token before JWT so Trustage crons work
	// without an admin-role JWT.
	var authenticator security.Authenticator
	if secMgr := svc.SecurityManager(); secMgr != nil {
		authenticator = secMgr.GetAuthenticator(ctx)
	}
	// Always wrapped: with neither an authenticator nor ADMIN_TOKEN,
	// RequireAdmin rejects every request (fail closed) instead of serving
	// stop/pause/backfill to anyone.
	adminHandler := httpmw.RequireAdmin(httpmw.AdminAuthConfig{
		Authenticator:   authenticator,
		SharedSecret:    cfg.AdminToken,
		ServiceCallers:  httpmw.ParseServiceCallers(cfg.AdminServiceCallers),
		ServiceAudience: cfg.GetResourceAudience(),
	}, adminMux)
	switch {
	case authenticator == nil && cfg.AdminToken == "":
		log.Error("no SecurityManager authenticator or ADMIN_TOKEN — admin endpoints reject all requests")
	case cfg.AdminToken != "":
		log.Info("admin endpoints protected with JWT and/or ADMIN_TOKEN")
	default:
		log.Info("admin endpoints protected with JWT authentication")
	}

	// ensureSchedule / removeSchedule are nil-safe no-ops when scheduling is
	// off, so the admin handlers can call them unconditionally. Both now EMIT
	// sources.scheduling.changed.v1 rather than touching Trustage inline — the
	// SourceSchedulingHandler (registered below) re-derives the desired state
	// from the source's live status and does the ensure/archive. This keeps the
	// schedule sync idempotent and order-independent across replicas.
	emitSchedulingChanged := func(ctx context.Context, id string) {
		if scheduleClient == nil {
			return
		}
		evtMgr := svc.EventsManager()
		if evtMgr == nil {
			return
		}
		env := eventsv1.NewEnvelope(eventsv1.TopicSourceSchedulingChanged,
			eventsv1.SourceSchedulingChangedV1{SourceID: id})
		if err := evtMgr.Emit(ctx, eventsv1.TopicSourceSchedulingChanged, env); err != nil {
			log.WithError(err).WithField("source_id", id).Warn("source-schedules: scheduling-changed emit failed")
		}
	}
	ensureSchedule := emitSchedulingChanged
	removeSchedule := emitSchedulingChanged
	// Boot reconcile: drive every source's schedule to match its status. Runs
	// detached so a slow/unavailable Trustage never blocks crawler startup.
	if scheduleClient != nil {
		go func() {
			bgCtx := context.WithoutCancel(ctx)
			rctx, cancel := context.WithTimeout(bgCtx, 5*time.Minute)
			defer cancel()
			all, err := sourceRepo.ListAll(rctx)
			if err != nil {
				log.WithError(err).Warn("source-schedules: boot reconcile ListAll failed")
				return
			}
			service.ReconcileSourceSchedules(rctx, scheduleClient, all, scheduleTarget)
		}()
	}

	// Admin: pause a source  (?id=N)
	adminMux.HandleFunc("/admin/sources/pause", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, `{"error":"invalid or missing id parameter"}`, http.StatusBadRequest)
			return
		}
		if opErr := sourceRepo.PauseSource(r.Context(), id); opErr != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, opErr.Error()), http.StatusInternalServerError)
			return
		}
		removeSchedule(r.Context(), id)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id, "status": "paused"})
	})

	// Admin: enable a source  (?id=N)
	adminMux.HandleFunc("/admin/sources/enable", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, `{"error":"invalid or missing id parameter"}`, http.StatusBadRequest)
			return
		}
		if opErr := sourceRepo.EnableSource(r.Context(), id); opErr != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, opErr.Error()), http.StatusInternalServerError)
			return
		}
		// Return URLs parked by a stop to the dequeue set.
		if n, parkErr := urlFrontier.UnparkSource(r.Context(), id); parkErr != nil {
			log.WithError(parkErr).WithField("source_id", id).Warn("source-enable: unparking frontier URLs failed")
		} else if n > 0 {
			log.WithField("source_id", id).WithField("urls", n).Info("source-enable: frontier URLs unparked")
		}
		ensureSchedule(r.Context(), id)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id, "status": "active"})
	})

	// Admin: stop a source and deactivate its PostgreSQL opportunity lineage.
	//
	// Query params: ?id=<source_id>&reason=<text>&operator=<actor>
	// `operator` is the audit identity (defaults to "unknown" when
	// the caller hasn't propagated one).
	adminMux.HandleFunc("/admin/sources/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, `{"error":"invalid or missing id parameter"}`, http.StatusBadRequest)
			return
		}
		operator := r.URL.Query().Get("operator")
		if operator == "" {
			operator = "unknown"
		}
		reason := r.URL.Query().Get("reason")
		now := time.Now().UTC()

		if stopErr := sourceRepo.StopSource(r.Context(), id, operator, now); stopErr != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, stopErr.Error()), http.StatusInternalServerError)
			return
		}
		removeSchedule(r.Context(), id)

		// The crawler cannot reach the product DB that holds the catalog:
		// record the deactivation; the dual-DB worker hides the listings
		// once in-flight ingest for the source has drained.
		if err := ingestQueue.RequestSourceDeactivation(r.Context(), id, "source stopped: "+reason); err != nil {
			log.WithError(err).WithField("source_id", id).Error("source-stop: queueing opportunity deactivation failed")
			http.Error(w, `{"error":"source stopped but queueing opportunity deactivation failed; retry request"}`, http.StatusInternalServerError)
			return
		}
		// Take the source's pending URLs out of the dequeue set. Best
		// effort: Dequeue also skips URLs of stopped sources.
		if n, parkErr := urlFrontier.ParkSource(r.Context(), id); parkErr != nil {
			log.WithError(parkErr).WithField("source_id", id).Warn("source-stop: parking frontier URLs failed")
		} else if n > 0 {
			log.WithField("source_id", id).WithField("urls", n).Info("source-stop: frontier URLs parked")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":     true,
			"id":     id,
			"status": "stopped",
			// Listings are hidden asynchronously by the worker.
			"deactivation": "queued",
			"operator":     operator,
			"reason":       reason,
			"stopped_at":   now,
		})
	})

	// Admin: health report -- all sources ordered by worst health first
	adminMux.HandleFunc("/admin/sources/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		sources, opErr := sourceRepo.ListHealthReport(r.Context())
		if opErr != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, opErr.Error()), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count":   len(sources),
			"sources": sources,
		})
	})

	// ── Trustage-driven endpoints ──────────────────────────────────
	//
	// These are called by Trustage workflow instances (on a schedule)
	// as simple fan-in targets. Every one of them is idempotent and
	// short-lived; the heavy lifting happens either in-process
	// (retention sweeps, which touch only our own tables) or in a
	// goroutine that emits a NATS event (crawl dispatch).

	// Admin: list source IDs that are due for a crawl right now.
	// Kept for operator tooling and dashboards.
	adminMux.HandleFunc("GET /admin/sources/due", func(w http.ResponseWriter, r *http.Request) {
		limit := 500
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 2000 {
				limit = n
			}
		}
		sources, err := sourceRepo.ListDue(r.Context(), time.Now().UTC(), limit)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusInternalServerError)
			return
		}
		ids := make([]string, 0, len(sources))
		for _, s := range sources {
			ids = append(ids, s.ID)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"count": len(ids), "ids": ids})
	})

	// Per-source crawl: each source's own Trustage schedule POSTs here at the
	// source's cadence. Emits exactly one crawl.requests.v1 for {id}, gated by
	// backpressure (429 + Retry-After when the pipeline is saturated).
	adminMux.HandleFunc("POST /admin/sources/{id}/crawl",
		service.SourceCrawlHandler(svc, sourceRepo, crawlAdmitter))

	// Schedule reconcile backstop: Trustage fires this periodically to heal
	// drift between sources.status and the per-source Trustage schedules.
	adminMux.HandleFunc("POST /admin/sources/schedules/reconcile",
		service.ScheduleReconcileHandler(sourceRepo, scheduleClient, scheduleTarget))

	// Overdue catch-up sweep: dispatches sources at least an hour past due —
	// the ticks the per-source schedules lost to a closed backpressure gate,
	// a never-activated workflow, or Trustage downtime. Static-synced cron;
	// see definitions/trustage/source-crawl-overdue.json.
	adminMux.HandleFunc("POST /admin/sources/crawl-overdue",
		service.CrawlOverdueHandler(svc, sourceRepo, sourceRepo, crawlAdmitter, liveInt(settings, crawlsettings.KeyCrawlOverdueBatch)))

	// Crawl-pipeline liveness watchdog: ERROR-logs (and reports) when sources
	// are due but nothing has crawled in hours. Static-synced cron; see
	// definitions/trustage/crawl-watchdog.json.
	watchdog := service.CrawlWatchdogHandler(crawlRepo, sourceRepo)
	adminMux.HandleFunc("GET /admin/crawl/watchdog", watchdog)

	// Resumable-run watchdog: re-drives crawl_runs whose lease lapsed (crashed
	// owner, lost/deferred continuation) and fails runs past the stuck ceiling.
	// Static-synced cron; see definitions/trustage/crawl-runs-sweep.json.
	adminMux.HandleFunc("POST /admin/crawl/runs/sweep",
		service.CrawlRunWatchdogHandler(svc, crawlRunRepo, crawlAdmitter,
			cfg.CrawlRunWatchdogBatch, cfg.CrawlRunStuckMaxAttempts, runLeaseTTLSec))
	adminMux.HandleFunc("POST /admin/crawl/watchdog", watchdog)

	// Admin: bulk reset quality-window counters on all active sources.
	// Trustage fires this weekly; see definitions/trustage/sources-quality-window-reset.json.
	adminMux.HandleFunc("POST /admin/sources/quality-reset",
		service.QualityResetHandler(sourceRepo))

	// Admin: nudge health_score toward 1.0 for all active sources.
	// Trustage fires this hourly; see definitions/trustage/sources-health-decay.json.
	adminMux.HandleFunc("POST /admin/sources/health-decay",
		service.HealthDecayHandler(sourceRepo))

	// Admin: enqueue AI recipe generation for recipe-less sources. Trustage fires
	// this every 15 min; see definitions/trustage/sources-recipe-backfill.json.
	// No-op while RECIPE_ENABLED=false. The endpoint only enumerates + emits
	// recipe.generate.v1; generation runs on the event consumers, so it scales by
	// adding crawler replicas.
	adminMux.HandleFunc("POST /admin/recipes/backfill",
		service.RecipeBackfillHandler(service.RecipeBackfillDeps{
			Sources: sourceRepo,
			Enabled: cfg.RecipeEnabled,
			Targets: service.RecipeBackfillTargets,
			Limit:   cfg.RecipeBackfillLimit,
			LimitFn: liveInt(settings, crawlsettings.KeyRecipeBackfillLimit),
			Emit: func(emitCtx context.Context, sourceID string) error {
				evtMgr := svc.EventsManager()
				if evtMgr == nil {
					return fmt.Errorf("recipe-backfill: events manager not configured")
				}
				env := eventsv1.NewEnvelope(eventsv1.TopicRecipeGenerate, eventsv1.RecipeGenerateV1{SourceID: sourceID})
				return evtMgr.Emit(emitCtx, eventsv1.TopicRecipeGenerate, env)
			},
		}))

	// Admin: automatic source discovery. Trustage fires this daily (see
	// definitions/trustage/sources-discovery.json); the endpoint only wakes
	// the source-discovery background loop, which runs one bounded run at a
	// time and inserts what it finds PAUSED, pending operator review.
	sourceDiscovery := newSourceDiscovery(ctx, svc, cfg, sourceRepo, recipeRepo, optOuts)
	adminMux.HandleFunc("POST /admin/sources/discovery/run", sourceDiscovery.Handler())

	// Admin: peel how_to_apply via NVIDIA Build (same INFERENCE_* as recipes).
	// Trustage: definitions/trustage/how-to-apply-backfill.json every 15m.
	// The opportunities table lives in the product database, not the crawl
	// database, in the split deployment (PRODUCT_DATABASE_URL).
	howToApplySQL, howToApplyErr := howtoapply.ResolveTargetDB(ctx,
		sqlDBFromPool(ctx, svc.DatastoreManager().GetPool(ctx, productPoolName)),
		sqlDBFromPool(ctx, pool))
	howToApplyUnavailable := ""
	if howToApplyErr != nil {
		howToApplyUnavailable = howToApplyErr.Error()
		log.WithError(howToApplyErr).Warn("how-to-apply backfill disabled")
	}
	howToApplyDeps := service.HowToApplyBackfillDeps{
		DB:            howToApplySQL,
		Unavailable:   howToApplyUnavailable,
		Peeler:        howToApplyPeeler,
		Limit:         cfg.HowToApplyBackfillLimit,
		Concurrency:   cfg.HowToApplyBackfillConcurrency,
		LimitFn:       liveInt(settings, crawlsettings.KeyHowToApplyBackfillLimit),
		ConcurrencyFn: liveInt(settings, crawlsettings.KeyHowToApplyBackfillConcurrency),
		IntervalFn:    func() time.Duration { return settings.Duration(crawlsettings.KeyHowToApplyBackfillInterval) },
	}
	adminMux.HandleFunc("POST /admin/how-to-apply/backfill", service.HowToApplyBackfillHandler(howToApplyDeps))
	adminMux.HandleFunc("GET /admin/how-to-apply/backlog", service.HowToApplyBacklogHandler(howToApplySQL, howToApplyUnavailable))

	// Destination enrichment: read each live job listing's employer or ATS
	// page and prefer its fields (pkg/destination). Writes the product
	// opportunities table, like the how-to-apply backfill.
	var destinationDB func(context.Context, bool) *gorm.DB
	switch productPool := svc.DatastoreManager().GetPool(ctx, productPoolName); {
	case productPool != nil:
		destinationDB = productPool.DB
	case howToApplyErr == nil && howToApplySQL != nil:
		destinationDB = dbFn // single-database dev setup holding opportunities
	}
	var destinationRunner *destination.Runner
	var destinationStore *destination.Store
	if destinationDB != nil && cfg.DestinationEnrichInterval > 0 {
		var llm destination.LLMExtractor
		if extractor != nil {
			llm = extractor
		}
		policy := destination.DefaultPolicy()
		policy.Recheck = cfg.DestinationRecheck
		policy.RewriteApplyURL = cfg.DestinationRewriteApplyURL
		destinationRunner, destinationStore = service.NewDestinationRunner(service.DestinationEnrichDeps{
			DB: destinationDB, UserAgent: cfg.UserAgent, HostLimiter: hostLimiter, LLM: llm,
			HopTimeout: time.Duration(cfg.DestinationHTTPTimeoutSec) * time.Second,
			MaxHops:    cfg.DestinationMaxHops, MaxShorteners: cfg.DestinationMaxShorteners,
			HostInterval: cfg.DestinationHostInterval, LLMMaxPerTick: cfg.DestinationLLMMaxPerTick,
			Policy: policy, OptOuts: optOuts,
			Runner: destination.RunnerConfig{
				Interval: cfg.DestinationEnrichInterval, Batch: cfg.DestinationEnrichBatch,
				Concurrency: cfg.DestinationEnrichConcurrency, SeedPerTick: cfg.DestinationBackfillPerTick,
				RequeuePerTick: cfg.DestinationRequeuePerTick,
				PerHostPerTick: cfg.DestinationPerHostPerTick, BacklogPause: cfg.DestinationBacklogPause,
			},
		})
	} else if cfg.DestinationEnrichInterval > 0 {
		log.Warn("destination enrichment disabled: no database holds the opportunities table (set PRODUCT_DATABASE_URL)")
	}
	adminMux.HandleFunc("GET /admin/destination/stats", service.DestinationStatsHandler(destinationStore))

	// Admin: authoritative PostgreSQL ingestion pressure.
	adminMux.HandleFunc("GET /admin/crawl/status", func(w http.ResponseWriter, r *http.Request) {
		stats, err := ingestQueue.Stats(r.Context())
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"paused":                 err != nil || stats.Pending >= cfg.IngestMaxPending || stats.OldestAge >= cfg.IngestMaxOldestAge,
			"pending":                stats.Pending,
			"oldest_age_seconds":     int64(stats.OldestAge / time.Second),
			"max_pending":            cfg.IngestMaxPending,
			"max_oldest_age_seconds": int64(cfg.IngestMaxOldestAge / time.Second),
		}
		if err != nil {
			resp["error"] = err.Error()
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	// Admin: recent crawl jobs for a source.
	adminMux.HandleFunc("GET /admin/crawl_jobs",
		service.CrawlJobsAdminHandler(crawlRepo))

	// Init options: HTTP admin + the background loops (internal-overdue
	// sweep when Trustage schedules are down, crawl retention), registered
	// as one Frame background consumer: Frame keeps only the last
	// WithBackgroundConsumer, so each loop must not be registered alone.
	overdueBatch := liveInt(settings, crawlsettings.KeyCrawlOverdueBatch)
	overdueInterval := cfg.InternalOverdueInterval
	retentionInterval := cfg.RetentionInterval
	loops := service.BackgroundLoops(
		overdueInterval, func(bgCtx context.Context) error {
			return service.RunInternalOverdueLoop(bgCtx, svc, sourceRepo, sourceRepo, crawlAdmitter, overdueBatch, overdueInterval)
		},
		retentionInterval, func(bgCtx context.Context) error {
			return service.RunRetentionLoop(bgCtx, dbFn, repository.DefaultRetentionPolicy(), retentionInterval)
		},
	)
	// The in-process how-to-apply backfill drains the backlog between the
	// Trustage ticks (HOW_TO_APPLY_BACKFILL_INTERVAL; needs inference and the
	// product database).
	// The loop is registered whenever it can run: its interval is a live
	// setting, and 0 pauses it without a restart.
	howToApplyInterval := settings.Duration(crawlsettings.KeyHowToApplyBackfillInterval)
	if howToApplyDeps.DB != nil && howToApplyDeps.Peeler != nil {
		loops = append(loops, background.Loop{Name: "how-to-apply-backfill", Run: func(bgCtx context.Context) error {
			return service.RunHowToApplyBackfillLoop(bgCtx, howToApplyDeps, howToApplyInterval)
		}})
	}
	loops = append(loops, background.Loop{Name: "crawl-settings", Run: settings.Run})
	loops = append(loops, background.Loop{Name: "source-discovery", Run: sourceDiscovery.Loop})
	if destinationRunner != nil {
		loops = append(loops, background.Loop{Name: "destination-enrich", Run: destinationRunner.Run})
	}
	if loader != nil {
		loops = append(loops, loader.Loop())
	}
	if analyticsClient != nil {
		loops = append(loops, analyticsClient.Loop())
	}
	log.WithField("background_loops", background.Names(loops...)).
		WithField("internal_overdue_interval", overdueInterval.String()).
		WithField("retention_interval", retentionInterval.String()).
		WithField("how_to_apply_backfill_interval", howToApplyInterval.String()).
		WithField("how_to_apply_backfill_limit", howToApplyDeps.LimitFn()).
		WithField("how_to_apply_backfill_concurrency", howToApplyDeps.ConcurrencyFn()).
		WithField("destination_enrich_interval", cfg.DestinationEnrichInterval.String()).
		Info("crawler: background loops")
	initOpts := []frame.Option{frame.WithHTTPHandler(adminHandler), background.Option(loops...)}

	svc.Init(ctx, initOpts...)

	// Readiness is "the database answers". Zero active sources is a normal
	// state (fresh install, every source paused) and is not a readiness fault.
	svc.AddHealthCheck(newDBReadiness(ctx, dbFn))

	// Run the service. Frame handles signal-based shutdown, HTTP serving
	// (with /healthz), and the background consumer lifecycle.
	if runErr := svc.Run(ctx, ""); runErr != nil {
		log.WithError(runErr).Fatal("service exited with error")
	}
}

// resolveScheduleTarget builds where per-source crawl workflows call back and
// how their step authenticates (CRAWL_BASE_URL, TRUSTAGE_WORKFLOW_AUTH).
func resolveScheduleTarget(cfg *crawlerconfig.CrawlerConfig) (service.ScheduleTarget, error) {
	auth, err := trustagedefs.NewStepAuth(cfg.TrustageWorkflowAuth, cfg.AdminToken)
	if err != nil {
		return service.ScheduleTarget{}, err
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.CrawlBaseURL), "/")
	if base == "" {
		ns, nsErr := trustagedefs.ResolveNamespace(cfg.WorkflowNamespace, trustagedefs.DefaultServiceAccountNamespaceFile)
		if nsErr != nil {
			return service.ScheduleTarget{}, fmt.Errorf("CRAWL_BASE_URL is unset and %w", nsErr)
		}
		base = "http://opportunities-crawler." + ns + ".svc"
	}
	return service.ScheduleTarget{BaseURL: base, Auth: auth}, nil
}

// renderTrustageWorkflows renders TRUSTAGE_WORKFLOWS_DIR for this namespace
// and auth mode into a temporary directory and returns it.
func renderTrustageWorkflows(ctx context.Context, cfg *crawlerconfig.CrawlerConfig) (string, error) {
	auth, err := trustagedefs.NewStepAuth(cfg.TrustageWorkflowAuth, cfg.AdminToken)
	if err != nil {
		return "", err
	}
	ns, err := trustagedefs.ResolveNamespace(cfg.WorkflowNamespace, trustagedefs.DefaultServiceAccountNamespaceFile)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "trustage-workflows-")
	if err != nil {
		return "", fmt.Errorf("create render dir: %w", err)
	}
	n, err := trustagedefs.RenderDir(cfg.TrustageWorkflowsDir, dir, trustagedefs.Vars{Namespace: ns}, auth)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	util.Log(ctx).WithField("definitions", n).WithField("namespace", ns).
		WithField("auth", auth.Mode()).Info("trustage workflow definitions rendered")
	return dir, nil
}

// productPoolName is the Frame datastore pool for PRODUCT_DATABASE_URL.
const productPoolName = "product"

// sqlDBFromPool unwraps a Frame pool to *sql.DB, or nil.
func sqlDBFromPool(ctx context.Context, p pool.Pool) *sql.DB {
	if p == nil {
		return nil
	}
	gdb := p.DB(ctx, false)
	if gdb == nil {
		return nil
	}
	sdb, err := gdb.DB()
	if err != nil {
		return nil
	}
	return sdb
}
