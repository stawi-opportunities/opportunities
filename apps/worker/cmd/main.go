// Command worker drains PostgreSQL job ingestion work into the canonical
// PostgreSQL serving tables, then embeds opportunities via Frame Queue.
//
// Long-running process model (Frame async decision tree):
//
//   - Postgres drain loop + catalog-command runner → one Frame background
//     consumer (pkg/background); Frame owns the goroutine and ties exit to
//     service shutdown.
//   - Concurrent claim processing → Frame workerpool (WorkManager ants pool).
//   - Opportunity embedding (external HTTP) → Frame Queue subscriber
//     (WORKER_EMBED_QUEUE_URL) with durable retry — prefer GCP Pub/Sub.
//   - Path A fan-out → MATCHING_FANOUT_QUEUE_URL (GCP Pub/Sub to matching).
//
// Critical data path is Postgres (crawl queue + product catalog). Pub/Sub
// carries async stages that can absorb bursts. NATS is not required here.
package main

import (
	"context"
	"os"
	"strings"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"

	// GCP Pub/Sub for embed + fan-out (durable, multi-consumer capable).
	_ "gocloud.dev/pubsub/gcppubsub"

	workercfg "github.com/stawi-opportunities/opportunities/apps/worker/config"
	workersvc "github.com/stawi-opportunities/opportunities/apps/worker/service"
	"github.com/stawi-opportunities/opportunities/pkg/background"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
	"github.com/stawi-opportunities/opportunities/pkg/queueurl"
	"github.com/stawi-opportunities/opportunities/pkg/redact"
)

func main() {
	ctx := context.Background()
	cfg, err := workercfg.Load()
	if err != nil {
		util.Log(ctx).WithError(err).Fatal("worker: load config")
	}

	// The product catalog (PRODUCT_DATABASE_URL) is a second Frame pool, as in
	// the crawler, instead of an unmanaged gorm.Open connection: Frame owns its
	// lifecycle, pool limits and tracing, and statements carry the caller ctx.
	opts := []frame.Option{
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
	}
	if dsn := strings.TrimSpace(cfg.ProductDatabaseURL); dsn != "" {
		opts = append(opts, frame.WithDatastoreConnectionWithName(productPoolName, dsn, false))
	}
	ctx, svc := frame.NewServiceWithContext(ctx, opts...)
	defer svc.Stop(ctx)

	pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	if pool == nil {
		util.Log(ctx).Fatal("worker: DATABASE_URL is required")
	}
	store := jobqueue.New(pool.DB)
	if productPool := svc.DatastoreManager().GetPool(ctx, productPoolName); productPool != nil {
		store = store.WithProductDB(productPool.DB)
		util.Log(ctx).Info("worker: dual-DB mode (crawl DATABASE_URL + product PRODUCT_DATABASE_URL)")
	} else {
		util.Log(ctx).Warn("worker: PRODUCT_DATABASE_URL unset — single-DB mode (dev only)")
	}
	unpeeledMode, err := jobqueue.ParseUnpeeledMode(cfg.HowToApplyUnpeeledMode)
	if err != nil {
		util.Log(ctx).WithError(err).Fatal("worker: invalid HOW_TO_APPLY_UNPEELED_MODE")
	}
	// Transitional: a worker that starts before the matching setup Job has
	// added opportunity_sources.source_url must not dead-letter ingest.
	if has, derr := store.DetectLineageColumns(ctx); derr != nil || !has {
		util.Log(ctx).WithError(derr).
			Warn("worker: opportunity_sources.source_url missing; listings' page URLs are not recorded until the next restart")
	}
	store = store.WithIngestLease(cfg.PostgresLease).WithUnpeeledMode(unpeeledMode)
	util.Log(ctx).WithField("how_to_apply_unpeeled_mode", string(unpeeledMode)).Info("worker: unpeeled listing policy")
	reconcileMode, rerr := jobqueue.ParseReconcileMode(cfg.ReconcileMode)
	if rerr != nil {
		util.Log(ctx).WithError(rerr).Fatal("worker: invalid RECONCILE_MODE")
	}
	store = store.WithReconcilePolicy(jobqueue.ReconcilePolicy{
		Mode: reconcileMode, Grace: cfg.ReconcileGrace,
		MaxFraction: cfg.ReconcileMaxFraction, MaxRows: cfg.ReconcileMaxRows,
		MinRows: cfg.ReconcileMinRows, MissedPasses: cfg.ReconcileMissedPasses,
	})
	util.Log(ctx).WithField("reconcile_mode", string(reconcileMode)).Info("worker: source reconciliation policy")
	processor := workersvc.NewPostgresProcessor(store, "",
		cfg.PostgresBatchSize, cfg.PostgresConcurrency, cfg.PostgresPollInterval,
		cfg.PostgresLease, cfg.PostgresMaxAttempts,
	).WithService(svc)

	// BackgroundConsumer is registered at Init so Frame starts it inside
	// Run() under managed lifecycle (never a bare go processor.Run).
	// Catalog commands (e.g. hide a stopped source's listings) are written
	// by the crawler, which cannot reach the product DB; the worker applies
	// them.
	commands := workersvc.NewCatalogCommandRunner(store, 0)

	// One embedding client for the live embed handler and the re-embed loop.
	var ex *extraction.Extractor
	var embModel string
	if cfg.EmbeddingBaseURL != "" {
		var embBase, embKey string
		embBase, embModel, embKey = extraction.ResolveEmbedding(
			cfg.EmbeddingProvider, cfg.EmbeddingBaseURL, cfg.EmbeddingModel, cfg.EmbeddingAPIKey,
		)
		ex = extraction.New(extraction.Config{
			EmbeddingBaseURL:    embBase,
			EmbeddingAPIKey:     embKey,
			EmbeddingModel:      embModel,
			EmbeddingDimensions: cfg.EmbeddingDimensions,
			EmbeddingInputType:  cfg.EmbeddingInputType,
			// Background backlog drains share the GPU with user-facing chat.
			EmbeddingMaxConcurrency: cfg.EmbeddingMaxConcurrency,
			// The embedding API takes EMBEDDING_API_KEY, not the service's
			// OAuth bearer (which would overwrite that Authorization header),
			// and the extractor retries transport errors and 429/5xx itself
			// (Frame does not retry underneath): outbound.Options.
			// HTTP_CLIENT_TIMEOUT still sets the deadline.
			HTTPClient: svc.HTTPClientManager().Client(ctx, outbound.Options(cfg.GetHTTPClientTimeout())...),
		})
	}
	// Listing vectors older than extraction.DocumentEmbedVersion are rebuilt
	// in bounded batches (REEMBED_BATCH listings per REEMBED_INTERVAL).
	var reembed *workersvc.Reembedder
	if ex != nil && cfg.ReembedEnabled {
		reembed = workersvc.NewReembedder(store, ex, cfg.ReembedBatch, cfg.ReembedInterval)
	}
	expiry := catalogExpiry(ctx, cfg, store)
	loops := workersvc.BackgroundLoops(processor, commands, expiry, reembed)
	initOpts := []frame.Option{background.Option(loops...)}

	// Optional durable embed + fan-out via Pub/Sub. Never register a GCP
	// transport without credentials — Frame fatals on open failure and would
	// take down the postgres drain. Skip quietly when misconfigured.
	embedURL := strings.TrimSpace(cfg.WorkerEmbedQueueURL)
	embedSubURL := strings.TrimSpace(cfg.WorkerEmbedSubscribeURL)
	if embedSubURL == "" {
		embedSubURL = embedURL
	}
	fanOutURL := strings.TrimSpace(cfg.MatchingFanOutQueueURL)

	var embedPub workersvc.EmbedPublisher
	canGCP := gcpCredentialsOK()
	if (isGCPURL(embedURL) || isGCPURL(fanOutURL)) && !canGCP {
		util.Log(ctx).Warn("worker: GCP Pub/Sub URLs set but GOOGLE_APPLICATION_CREDENTIALS missing/unreadable — embed/fan-out disabled; drain continues")
		embedURL, embedSubURL, fanOutURL = "", "", ""
	}

	if ex != nil && embedURL != "" {
		embedH := workersvc.NewEmbedHandler(store, ex)
		embedPub = workersvc.NewFrameEmbedPublisher(svc, eventsv1.SubjectWorkerEmbed)
		processor.WithEmbedPublisher(embedPub)
		initOpts = append(initOpts,
			queueurl.RegisterPublisher(eventsv1.SubjectWorkerEmbed, embedURL),
			frame.WithRegisterSubscriber(eventsv1.SubjectWorkerEmbed, embedSubURL, embedH),
		)
		if fanOutURL != "" {
			// Path A: after embed, publish to matching so new jobs fan out live.
			embedH.WithFanOutPublisher(workersvc.NewFrameFanOutPublisher(svc, eventsv1.SubjectOpportunityFanOut))
			initOpts = append(initOpts,
				queueurl.RegisterPublisher(eventsv1.SubjectOpportunityFanOut, fanOutURL),
			)
			util.Log(ctx).WithField("queue", eventsv1.SubjectOpportunityFanOut).
				Info("worker: opportunity fan-out publish enabled")
		} else {
			util.Log(ctx).Warn("worker: MATCHING_FANOUT_QUEUE_URL unset — Path A fan-out not published")
		}
		util.Log(ctx).WithField("model", embModel).WithField("dims", cfg.EmbeddingDimensions).
			WithField("publish", redact.URL(embedURL)).WithField("subscribe", redact.URL(embedSubURL)).
			Info("worker: opportunity embedding via Frame Queue")
	} else {
		util.Log(ctx).Warn("worker: embedding queue disabled (need EMBEDDING_BASE_URL + WORKER_EMBED_QUEUE_URL + credentials)")
	}

	// Stawi CV Hire listings: the ATS publishes each job's listing state;
	// this worker owns the catalog, so it applies them.
	if u := strings.TrimSpace(cfg.EmployerListingQueueURL); u != "" {
		initOpts = append(initOpts, frame.WithRegisterSubscriber(eventsv1.SubjectEmployerListing, u,
			workersvc.NewEmployerListingHandler(store, embedPub)))
		util.Log(ctx).WithField("subscribe", redact.URL(u)).Info("worker: employer (ATS) listings consumed")
	} else {
		util.Log(ctx).Warn("worker: EMPLOYER_LISTING_QUEUE_URL unset — Stawi CV Hire jobs never reach the public board")
	}

	svc.Init(ctx, initOpts...)
	// Catch-all events stream: ack-and-skip unknown topics (loose mode).
	// Worker does not depend on NATS Events for the ingest path.
	if mgr := svc.EventsManager(); mgr != nil {
		mgr.SetStrict(false)
	}

	util.Log(ctx).WithField("background_loops", background.Names(loops...)).Info("worker: starting")
	if err := svc.Run(ctx, ""); err != nil {
		util.Log(ctx).WithError(err).Fatal("worker: frame.Run failed")
	}
}

func isGCPURL(u string) bool {
	u = strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(u, "gcppubsub://") || strings.Contains(u, "protocol=gcppubsub")
}

func gcpCredentialsOK() bool {
	// ADC via well-known env, or GCE/GKE metadata (not available on OCI).
	if p := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true
		}
		return false
	}
	// Explicit opt-in for environments that inject ADC another way.
	return os.Getenv("GOOGLE_CLOUD_ALLOW_DEFAULT_ADC") == "true"
}

// catalogExpiry builds the retention expiry sweep from the RETENTION_EXPIRE_*
// settings, or returns nil when RETENTION_EXPIRE_MODE is off.
func catalogExpiry(ctx context.Context, cfg workercfg.Config, store *jobqueue.Store) *workersvc.CatalogExpiry {
	mode, err := jobqueue.ParseReconcileMode(cfg.RetentionExpireMode)
	if err != nil {
		util.Log(ctx).WithError(err).Fatal("worker: invalid RETENTION_EXPIRE_MODE")
	}
	util.Log(ctx).WithField("retention_expire_mode", string(mode)).
		WithField("min_age", cfg.RetentionExpireMinAge.String()).WithField("max_age", cfg.RetentionExpireMaxAge.String()).
		Info("worker: catalog retention expiry policy")
	if mode == jobqueue.ReconcileOff {
		return nil
	}
	return workersvc.NewCatalogExpiry(store, jobqueue.ExpiryPolicy{
		Mode: mode, MinAge: cfg.RetentionExpireMinAge, MissedRuns: cfg.RetentionExpireMissedRuns,
		MaxAge: cfg.RetentionExpireMaxAge, ClosedGrace: cfg.RetentionExpireClosedGrace,
		MaxFraction: cfg.RetentionExpireMaxFraction,
		MaxRows:     cfg.RetentionExpireMaxRows, MinRows: cfg.RetentionExpireMinRows, MaxTotal: cfg.RetentionExpireMaxTotal,
	}, cfg.RetentionExpireInterval)
}

// productPoolName is the Frame datastore pool for PRODUCT_DATABASE_URL.
const productPoolName = "product"
