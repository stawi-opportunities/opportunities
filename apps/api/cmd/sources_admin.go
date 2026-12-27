// apps/api/cmd/sources_admin.go
//
// Admin surface for source CRUD + verification lifecycle. The crawler
// owns the operational primitives (pause/enable, scheduler-tick,
// reachability probe); this file is the canonical CRUD endpoint set —
// it is what an operator UI calls when reviewing the discovered queue,
// onboarding a new careers page, or rejecting a flaky source.
//
// All endpoints are namespaced under /admin/sources and gated by
// requireAdmin: it verifies the Bearer JWT with the service's OIDC
// authenticator (the edge gateway does not verify tokens; see admin_gate.go),
// requires the 'admin' role, then runs the optional Keto check. It returns
// 401 (no or unverifiable token), 403 (no admin role or Keto denial) or 503
// (Keto unreachable).
// The JS auth-runtime exposes getRoles() that parses the same JWT
// shape, so the React app self-gates symmetrically — but requireAdmin
// IS the security boundary; the UI check is defense-in-depth.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/oracleorc"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/pdfadverts"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/sitemapcrawler"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/smartrecruiters"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/structured"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/workday"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/definitions"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freshness"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/sourcedryrun"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// sourceAdminRepo is the narrow slice of repository.SourceRepository the
// admin handlers use. Pulled into an interface so handler-level tests
// can run against an in-memory fake without standing up Postgres.
type sourceAdminRepo interface {
	GetByID(ctx context.Context, id string) (*domain.Source, error)
	Create(ctx context.Context, s *domain.Source) error
	Update(ctx context.Context, id string, fields map[string]any) error
	HardDelete(ctx context.Context, id string) error
	DisableSource(ctx context.Context, id string) error
	PauseSource(ctx context.Context, id string) error
	EnableSource(ctx context.Context, id string) error
	StopSource(ctx context.Context, id, operator string, at time.Time) error
	StartSource(ctx context.Context, id string) error
	Approve(ctx context.Context, id, operator string, at time.Time) error
	ApproveDiscovered(ctx context.Context, id, operator string, at time.Time) (bool, error)
	Reject(ctx context.Context, id, reason string) error
	ListWithFilters(ctx context.Context, f repository.ListFilter) ([]*domain.Source, int64, error)
	ListByStatuses(ctx context.Context, statuses []domain.SourceStatus, limit int) ([]*domain.Source, error)
	ListDiscoveryQueue(ctx context.Context, statuses []domain.SourceStatus, limit int) ([]*domain.Source, error)

	// Adaptive recrawl surface (Plan D3). Used by the rescore handler
	// to force-recompute a source's score without waiting for the next
	// scheduler tick.
	LoadSignals(ctx context.Context) (map[string]freshness.SourceSignals, error)
	UpdateScoreAndNextCrawl(ctx context.Context, sourceID string, score float64, nextCrawlAt time.Time) error
}

// adminVerifier is the narrow slice of sourceverify.Dispatcher used by
// handlers. Lifted to an interface so tests can stub the verifier.
type adminVerifier interface {
	// Verify runs the network checks (no writes); Persist stores the
	// report. The admin handler persists in its audit transaction.
	Verify(ctx context.Context, sourceID string) (*domain.Source, *domain.VerificationReport, error)
	Persist(ctx context.Context, src *domain.Source, report *domain.VerificationReport) error
}

// schedulingEmitFn emits sources.scheduling.changed.v1 for a source id.
// Best-effort: implementations log on failure and never return an error so
// a transient event-bus outage can't fail an admin request. nil is safe —
// the handlers guard before calling.
type schedulingEmitFn func(ctx context.Context, sourceID string)

// crawlDispatchFn emits one crawl.requests.v1 for a source. Returns
// (dispatched, reason, err). reason is non-empty when dispatched=false
// without error (source not active, backpressure, etc.).
type crawlDispatchFn func(ctx context.Context, sourceID string) (dispatched int, reason string, err error)

// sourcesAdmin bundles the dependencies the admin handlers need.
type sourcesAdmin struct {
	repo       sourceAdminRepo
	dispatcher adminVerifier
	registry   *opportunity.Registry
	recipes    *repository.RecipeRepository
	// emitScheduling signals the crawler to (re)sync a source's per-source
	// Trustage crawl schedule after a lifecycle mutation. nil when scheduling
	// events aren't wired (events plugin unavailable).
	emitScheduling schedulingEmitFn
	// dispatchCrawl lets operators kick a crawl from the SPA without talking
	// to the crawler service directly. nil → POST …/crawl returns 503.
	dispatchCrawl crawlDispatchFn
	// optOuts refuses creating a source on a site on the opt-out list (nil:
	// not checked).
	optOuts crawlpolicy.OptOuts
}

// notifyScheduling fires the scheduling-changed event for a source, if wired.
//
// It fires after the request's transaction commits: the crawler reads the
// source's status when it handles the event.
func (a *sourcesAdmin) notifyScheduling(ctx context.Context, sourceID string) {
	if a.emitScheduling == nil {
		return
	}
	afterCommit(ctx, func(c context.Context) { a.emitScheduling(c, sourceID) })
}

// registerSourcesAdmin opens the database via Frame, builds the verifier
// + handlers, and wires every /admin/sources/* route on the supplied
// mux. Auth (Bearer token) is applied per-route via requireAdmin.
//
// Failures during init are surfaced as warnings so the api keeps
// serving public traffic even when the admin surface is misconfigured.
// registerSourcesAdmin signature gained an optional loader so main.go can
// pass the shared *definitions.R2Loader rather than this function spinning
// up its own (which would double-poll R2 and ignore broadcast events).
// nil means R2 isn't configured — the /admin/definitions/* block stays
// disabled in that case.
func registerSourcesAdmin(ctx context.Context, mux *http.ServeMux, cfg *apiConfig, reg *opportunity.Registry, loader *definitions.R2Loader, emitScheduling schedulingEmitFn, dispatchCrawl crawlDispatchFn, generateRecipe recipeGenerateFn) {
	log := util.Log(ctx)

	fc, err := oidcboot.Load[fconfig.ConfigurationDefault](ctx)
	if err != nil {
		log.WithError(err).Warn("source admin: frame config or OIDC discovery load failed; admin endpoints disabled")
		return
	}

	// Build a Frame service purely for its datastore manager. We don't
	// actually run the service (svc.Run); we just borrow the connection
	// pool so the same env vars (POSTGRES_*) work as in crawler.
	//
	// In the split deployment DATABASE_URL is the product (matching)
	// database and CRAWL_DATABASE_URL the crawl database: the crawl-plane
	// surfaces (sources, recipes, runs, frontier, settings, audit, catalog
	// commands) use the crawl pool, the catalog surfaces the default pool.
	// Without CRAWL_DATABASE_URL both are the one database (single-DB mode).
	opts := []frame.Option{frame.WithConfig(&fc), frame.WithDatastore()}
	if dsn := strings.TrimSpace(cfg.CrawlDatabaseURL); dsn != "" {
		opts = append(opts, frame.WithDatastoreConnectionWithName(crawlPoolName, dsn, false))
	}
	_, svc := frame.NewServiceWithContext(ctx, opts...)

	pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	if pool == nil {
		log.Warn("source admin: no datastore pool; admin endpoints disabled")
		return
	}
	crawlDB := pool.DB
	separateCrawlDB := false
	if cp := svc.DatastoreManager().GetPool(ctx, crawlPoolName); cp != nil {
		crawlDB = cp.DB
		separateCrawlDB = true
		log.Info("source admin: crawl-plane surfaces on CRAWL_DATABASE_URL, catalog on DATABASE_URL")
	}
	rawCrawlDB := crawlDB
	// The crawl request admitter reads job_ingest_queue on the crawl plane.
	if dispatchCrawl != nil {
		emitCrawl := dispatchCrawl
		admit := jobqueue.NewCapacityAdmitter(jobqueue.New(rawCrawlDB), 50_000, 15*time.Minute, nil)
		dispatchCrawl = func(emitCtx context.Context, sourceID string) (int, string, error) {
			if granted, _ := admit.Admit(emitCtx, eventsv1.TopicCrawlRequests, 1); granted < 1 {
				return 0, "backpressure", fmt.Errorf("ingest queue at capacity; retry shortly")
			}
			return emitCrawl(emitCtx, sourceID)
		}
	}
	// Transaction-aware: a crawl-plane change and its audit row commit in one
	// transaction (requireAdminTx).
	crawlDB = repository.TxAware(crawlDB)
	adminTxDB = crawlDB
	repo := repository.NewSourceRepository(crawlDB)
	recipeRepo := repository.NewRecipeRepository(crawlDB).WithProductDB(pool.DB)
	auditRepo := adminaudit.NewRepository(crawlDB)
	adminAudit = auditRepo
	// The owner-managed crawl opt-out list: every probe, dry run and test
	// crawl below refuses a site on it.
	optOutRepo := optout.NewRepository(crawlDB)
	optOuts := optout.NewProvider(optOutRepo, 0)

	// Source URLs are operator- or discovery-supplied, so every probe
	// (reachability, sample extraction, recipe test crawls) goes
	// through the crawler's public-address-only client: after DNS resolution
	// it refuses loopback, private, link-local (cloud metadata) and CGNAT
	// addresses, which also covers redirects and DNS rebinding.
	verifyClient := newSourceVerifyClient(cfg.HTTPTimeoutSec)
	// Admin dry runs fetch real boards: refuse opted-out sites and pace each
	// host (robots.txt Crawl-delay included) as the crawler does.
	connClient := httpx.NewClientFromDoer(verifyClient, cfg.UserAgent).
		WithReliefWebAppName(cfg.ReliefWebAppName).WithOptOuts(optOuts).HonourCrawlDelay()
	connReg := buildAdminConnectorRegistry(connClient, httpx.NewHostLimiter(adminHostInterval))
	verifier := sourceverify.NewVerifier(sourceverify.Config{
		HTTP:       verifyClient,
		Connectors: connReg,
		Registry:   reg,
		OptOuts:    optOuts,
		UserAgent:  cfg.UserAgent,
	})
	// Wire the dispatcher onto Frame's workerpool. svc.WorkManager() is
	// the same pool that backs the queue subscribers, giving us bounded
	// parallelism for async source verification.
	dispatcher := sourceverify.NewDispatcher(verifier, repo, svc.WorkManager())

	_ = verifier // retained for future direct invocation; dispatcher wraps it for now.
	// Stock recipes (optional at api boot — same dir as crawler).
	if serr := stock.LoadDefault(); serr != nil {
		log.WithError(serr).Warn("source admin: stock recipes not loaded")
	}
	a := &sourcesAdmin{
		repo:           repo,
		dispatcher:     dispatcher,
		registry:       reg,
		recipes:        recipeRepo,
		emitScheduling: emitScheduling,
		dispatchCrawl:  dispatchCrawl,
		optOuts:        optOuts,
	}

	// Order matters: more specific patterns first.
	// Recipe routes must be registered before bare /admin/sources/{id} patterns
	// that could otherwise steal the path (Go 1.22+ ServeMux is specific-first
	// for method+path, but keep recipe paths registered via registerRecipesAdmin).
	settingsRepo := crawlsettings.NewRepository(crawlDB)
	registerRecipesAdmin(mux, repo, recipeRepo, reg, connClient, connReg, generateRecipe,
		func(c context.Context) float64 {
			t, err := strconv.ParseFloat(settingsRepo.ComponentValue(c, crawlsettings.ComponentCrawler, crawlsettings.KeyRecipePassThreshold), 64)
			if err != nil {
				return 0
			}
			return t
		})
	log.Info("source admin: recipe + test-crawl endpoints wired")

	mux.HandleFunc("GET /admin/sources/discovered", requireAdmin(a.handleListDiscovered))
	mux.HandleFunc("POST /admin/sources/{id}/verify", requireAdmin(a.handleVerify))
	mux.HandleFunc("POST /admin/sources/{id}/approve", requireAdminTx(a.handleApprove))
	mux.HandleFunc("POST /admin/sources/{id}/reject", requireAdminTx(a.handleReject))
	mux.HandleFunc("POST /admin/sources/{id}/pause", requireAdminTx(a.handlePause))
	mux.HandleFunc("POST /admin/sources/{id}/resume", requireAdminTx(a.handleResume))
	mux.HandleFunc("POST /admin/sources/{id}/stop", requireAdminTx(a.handleStop))
	mux.HandleFunc("POST /admin/sources/{id}/start", requireAdminTx(a.handleStart))
	mux.HandleFunc("POST /admin/sources/{id}/rescore", requireAdminTx(a.handleRescore))
	mux.HandleFunc("POST /admin/sources/{id}/crawl", requireAdmin(a.handleCrawl))
	mux.HandleFunc("GET /admin/sources/{id}", requireAdmin(a.handleGet))
	mux.HandleFunc("PUT /admin/sources/{id}", requireAdminTx(a.handleUpdate))
	mux.HandleFunc("DELETE /admin/sources/{id}", requireAdminTx(a.handleDelete))
	mux.HandleFunc("GET /admin/sources", requireAdmin(a.handleList))
	mux.HandleFunc("POST /admin/sources", requireAdminTx(a.handleCreate))

	// /admin/opt-outs — the owner-managed crawl opt-out list.
	registerOptOutAdmin(mux, &optOutAdmin{
		store: optOutRepo, sources: repo, emitScheduling: emitScheduling,
		refreshed: func(c context.Context) {
			if err := optOuts.Refresh(c); err != nil {
				util.Log(c).WithError(err).Warn("crawl opt-out list: refresh after change failed")
			}
		},
	})

	// /admin/trace/* reads the crawl chain from the crawl pool and the
	// canonicals (opportunities, identities) from the product pool.
	traceRepo := repository.NewTraceRepository(crawlDB).WithProductDB(pool.DB)
	registerTraceAdmin(mux, traceRepo, repo)
	registerDigestAdmin(mux, traceRepo)

	// /admin/crawl-runs — operator can inspect the crawl_runs state machine
	// per source and reset a wedged run (failing it frees the source's
	// single-flight slot so the next tick starts fresh). Same database pool as
	// the rest of the admin surface.
	crawlRunRepo := repository.NewCrawlRunRepository(crawlDB)
	registerCrawlRunAdmin(mux, crawlRunRepo)
	log.Info("source admin: /admin/crawl-runs (GET list, POST reset) wired")

	// /admin/frontier — operator surface for the D2 URL frontier.
	// Reuses the same Postgres pool. Read + requeue + delete only;
	// the worker side (enqueue / dequeue) is its own service.
	frontierRepo := frontier.NewAdminRepository(crawlDB)
	registerFrontierAdmin(mux, frontierRepo)
	log.Info("source admin: /admin/frontier wired")

	// Runtime crawl settings, source health and dry runs, crawl limits,
	// catalog operations, and the audit log.
	// The audit page reads both logs when the catalog has its own database:
	// the matching setup Job's catalog repairs are audited there.
	var auditView auditLister = auditRepo
	if separateCrawlDB {
		auditView = mergedAuditLister{crawl: auditRepo, product: adminaudit.NewRepository(pool.DB)}
	}
	registerAuditAdmin(mux, auditView)
	registerCrawlControlAdmin(mux, crawlControlDeps{
		CrawlDB:    crawlDB,
		ProductDB:  pool.DB,
		ProductSQL: func(c context.Context) (*sql.DB, error) { return pool.DB(c, false).DB() },
		Settings:   crawlsettings.NewService(crawlsettings.NewRepository(crawlDB)),
		Sources:    repo,
		Recipes:    recipeRepo,
		DryRun: sourcedryrun.New(sourcedryrun.Config{
			HTTP:             verifyClient,
			OptOuts:          optOuts,
			UserAgent:        cfg.UserAgent,
			ReliefWebAppName: cfg.ReliefWebAppName,
			Kinds:            reg,
			Connectors: func(c *httpx.Client) *connectors.Registry {
				return buildAdminConnectorRegistry(c, httpx.NewHostLimiter(adminHostInterval))
			},
		}),
		Matching: newMatchingAdminProxy(ctx, cfg.MatchingAdminURL),
	})
	log.Info("source admin: /admin/settings, /admin/audit, /admin/ops/*, dry runs wired")

	// Opportunity browse + sanitize (hide, clear fields/attributes) and the
	// ops overview (product + crawl planes).
	registerJobsAdmin(mux, pool.DB, crawlDB)
	mux.HandleFunc("GET /admin/variants/rejected", requireAdmin(variantsRejectedHandler(crawlDB)))
	log.Info("source admin: /admin/opportunities + /admin/ops/overview wired")

	// /admin/definitions/* — pluggable-definitions CRUD over R2. Reuses
	// the loader main.go already started so this surface, the per-replica
	// in-memory cache, and the broadcast subscriber all share one cache
	// (avoids double-polling R2 and ignoring NATS events). The S3 client
	// used for PutObject / DeleteObject is constructed here on the same
	// credentials.
	if loader != nil && cfg.R2AccountID != "" && cfg.R2ContentBucket != "" {
		s3Client := awss3.New(awss3.Options{
			Region:       "auto",
			Credentials:  awscreds.NewStaticCredentialsProvider(cfg.R2AccessKeyID, cfg.R2SecretAccessKey, ""),
			BaseEndpoint: aws.String(fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.R2AccountID)),
		})
		registerDefinitionsAdmin(mux, loader, s3Client, cfg.R2ContentBucket, "definitions", frameEmitter{svc: svc})
		log.Info("source admin: /admin/definitions/* wired (shared loader)")
	} else {
		log.Warn("source admin: R2 not configured; /admin/definitions/* disabled")
	}

	log.Info("source admin: endpoints registered under /admin/sources, /admin/trace, /admin/opportunities, /admin/definitions")
}

// adminHostInterval spaces admin dry-run requests to one host, matching
// the crawler's default CRAWL_HOST_INTERVAL.
const adminHostInterval = time.Second

// buildAdminConnectorRegistry returns crawl engines for verification and
// dry-run tests. Boards that need custom extract use recipes (recipe/test).
func buildAdminConnectorRegistry(client *httpx.Client, limiter *httpx.HostLimiter) *connectors.Registry {
	reg := connectors.NewRegistry()
	reg.Register(workday.New(client, workday.WithHostLimiter(limiter)))
	reg.Register(smartrecruiters.New(client, smartrecruiters.WithHostLimiter(limiter)))
	reg.Register(oracleorc.New(client, oracleorc.WithHostLimiter(limiter)))
	// The embedded profiles are validated by their tests and by the crawler
	// at startup; an admin build without them just lacks the engine.
	if pa, err := pdfadverts.New(client, pdfadverts.WithHostLimiter(limiter)); err == nil {
		reg.Register(pa)
	}
	reg.Register(sitemapcrawler.New(client, sitemapcrawler.WithHostLimiter(limiter)))
	reg.Register(structured.NewHTMLJSONLD(client, domain.SourceSchemaOrg))
	reg.Register(structured.NewHTMLJSONLD(client, domain.SourceGenericHTML))
	return reg
}

// ─────────────────────────────────────────────────────────────────────
// Handlers
// ─────────────────────────────────────────────────────────────────────

func (a *sourcesAdmin) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))

	filter := repository.ListFilter{
		Status:       domain.SourceStatus(q.Get("status")),
		Kind:         q.Get("kind"),
		Type:         domain.SourceType(q.Get("type")),
		Country:      q.Get("country"),
		Review:       domain.DiscoveryReview(q.Get("review")),
		DiscoveredBy: strings.TrimSpace(q.Get("discovered_by")),
		Limit:        limit,
		Offset:       offset,
	}
	if filter.Status != "" && !domain.IsKnownSourceStatus(filter.Status) {
		writeError(w, http.StatusBadRequest, "invalid_status",
			fmt.Sprintf("unknown status %q", filter.Status))
		return
	}
	if !domain.IsKnownDiscoveryReview(filter.Review) {
		writeError(w, http.StatusBadRequest, "invalid_review",
			fmt.Sprintf("unknown review %q (pending, accepted, dismissed)", filter.Review))
		return
	}

	sources, total, err := a.repo.ListWithFilters(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sources": sources,
		"total":   total,
		"limit":   filter.Limit,
		"offset":  filter.Offset,
	})
}

func (a *sourcesAdmin) handleListDiscovered(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	// The verify lifecycle plus the paused sources automatic discovery
	// proposed that wait for an operator review.
	sources, err := a.repo.ListDiscoveryQueue(r.Context(),
		[]domain.SourceStatus{domain.SourcePending, domain.SourceVerifying, domain.SourceVerified, domain.SourceRejected},
		limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": sources, "count": len(sources)})
}

func (a *sourcesAdmin) handleGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	writeJSON(w, http.StatusOK, src)
}

// createSourceRequest is the shape clients send to POST /admin/sources.
// All fields are optional except Type, BaseURL, and Kinds — the
// handler defaults the rest to sensible values that mirror the
// discovery flow.
type createSourceRequest struct {
	Type                     domain.SourceType   `json:"type"`
	Name                     string              `json:"name"`
	BaseURL                  string              `json:"base_url"`
	Country                  string              `json:"country"`
	Language                 string              `json:"language"`
	Priority                 *domain.Priority    `json:"priority"`
	CrawlIntervalSec         int                 `json:"crawl_interval_sec"`
	Kinds                    []string            `json:"kinds"`
	RequiredAttributesByKind map[string][]string `json:"required_attributes_by_kind"`
	AutoApprove              *bool               `json:"auto_approve"`
	// ListingPath is the definite jobs-listing location relative to
	// base_url ("" = base_url itself). Recipe generation learns the list
	// rule from this exact page — it is never guessed.
	ListingPath string `json:"listing_path"`
	// Informal marks a board of informal classifieds (domain.Source.Informal).
	Informal bool `json:"informal"`
	// Recipe is a stock recipe name (definitions/stock-recipes/{name}.json).
	// When set (or when base_url host matches a stock recipe), the recipe is
	// activated after create so the source is crawl-ready without a deploy.
	Recipe string `json:"recipe,omitempty"`
}

func (a *sourcesAdmin) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createSourceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.Type == "" || req.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "missing_field", "type and base_url are required")
		return
	}
	if !domain.IsKnownSourceType(req.Type) {
		writeError(w, http.StatusBadRequest, "unknown_type",
			fmt.Sprintf("type %q is not a crawl engine (known: %v)", req.Type, domain.KnownEngineTypes))
		return
	}
	if len(req.Kinds) == 0 {
		req.Kinds = []string{"job"}
	}
	for _, k := range req.Kinds {
		if a.registry != nil {
			if _, ok := a.registry.Lookup(k); !ok {
				writeError(w, http.StatusBadRequest, "unknown_kind",
					fmt.Sprintf("kind %q not in registry (known: %v)", k, a.registry.Known()))
				return
			}
		}
	}
	if sourceverify.IsBlockedURL(req.BaseURL) {
		writeError(w, http.StatusBadRequest, "blocked_url",
			"base_url host is on the platform blocklist")
		return
	}
	switch err := crawlpolicy.CheckOptOut(r.Context(), a.optOuts, req.BaseURL); {
	case errors.Is(err, crawlpolicy.ErrOptedOut):
		writeError(w, http.StatusBadRequest, "opted_out",
			"the site asked us to stop crawling it (crawl opt-out list): "+err.Error())
		return
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "opt_out_unavailable", err.Error())
		return
	}

	// Default is false: operator-created sources walk through
	// pending → verifying → verified and wait for an explicit
	// POST /admin/sources/{id}/approve. The operator can opt in to
	// auto-promotion by setting auto_approve=true on creation.
	autoApprove := false
	if req.AutoApprove != nil {
		autoApprove = *req.AutoApprove
	}
	priority := domain.PriorityNormal
	if req.Priority != nil {
		priority = *req.Priority
	}
	interval := req.CrawlIntervalSec
	if interval <= 0 {
		interval = 3600
	}
	lang := req.Language
	if lang == "" {
		lang = "en"
	}

	src := &domain.Source{
		Type:                     req.Type,
		Name:                     req.Name,
		BaseURL:                  req.BaseURL,
		Country:                  req.Country,
		Language:                 lang,
		Status:                   domain.SourcePending,
		Priority:                 priority,
		CrawlIntervalSec:         interval,
		HealthScore:              1.0,
		Config:                   "{}",
		Kinds:                    req.Kinds,
		RequiredAttributesByKind: req.RequiredAttributesByKind,
		AutoApprove:              autoApprove,
		ListingPath:              req.ListingPath,
		Informal:                 req.Informal,
	}
	if src.RequiredAttributesByKind == nil {
		src.RequiredAttributesByKind = map[string][]string{}
	}
	if err := a.repo.Create(r.Context(), src); err != nil {
		writeError(w, http.StatusInternalServerError, "create_failed", err.Error())
		return
	}
	// Attach stock recipe when named or host-matched so API boards are crawl-ready.
	if a.recipes != nil {
		name := strings.TrimSpace(req.Recipe)
		rec := stock.Get(name)
		if rec == nil {
			name, rec = stock.LookupByBaseURL(src.BaseURL)
		}
		if rec != nil {
			if aerr := a.recipes.Activate(r.Context(), src.ID, rec, 1.0, "stock:"+name, map[string]any{
				"source": "admin_create", "stock": name,
			}); aerr != nil {
				util.Log(r.Context()).WithError(aerr).WithField("source_id", src.ID).
					Warn("source admin: stock recipe activate failed")
			}
		}
	}
	// Operator-created sources land in SourcePending, but guard on live status
	// in case a future path creates one already active — only then does the
	// crawler need to ensure a schedule. Pending sources have no schedule yet.
	if src.Status == domain.SourceActive || src.Status == domain.SourceDegraded {
		a.notifyScheduling(r.Context(), src.ID)
	}
	a.logSource(r, "create", src.ID, nil)

	writeJSON(w, http.StatusCreated, src)
}

// updateSourceRequest enumerates the fields that can be edited via PUT.
// Status is intentionally NOT here — lifecycle transitions go through
// the dedicated endpoints (verify/approve/reject/pause/resume).
type updateSourceRequest struct {
	Name                      *string              `json:"name"`
	Country                   *string              `json:"country"`
	Language                  *string              `json:"language"`
	Priority                  *domain.Priority     `json:"priority"`
	CrawlIntervalSec          *int                 `json:"crawl_interval_sec"`
	Kinds                     *[]string            `json:"kinds"`
	RequiredAttributesByKind  *map[string][]string `json:"required_attributes_by_kind"`
	AutoApprove               *bool                `json:"auto_approve"`
	ExtractionPromptExtension *string              `json:"extraction_prompt_extension"`
	ListingPath               *string              `json:"listing_path"`
	// Informal marks a board of informal classifieds: its job ads are
	// screened for scams even when they name an employer.
	Informal *bool `json:"informal"`
	// FrontierEnabled is the D2 opt-in flag — flips the source's
	// crawl path to the URL-frontier model. Default (unset) leaves
	// the existing source-level execution path unchanged.
	FrontierEnabled *bool `json:"frontier_enabled"`
}

func (a *sourcesAdmin) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}

	var req updateSourceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}

	updates := map[string]any{}
	if req.Name != nil {
		updates["name"] = *req.Name
	}
	if req.Country != nil {
		updates["country"] = *req.Country
	}
	if req.Language != nil {
		updates["language"] = *req.Language
	}
	if req.Priority != nil {
		updates["priority"] = *req.Priority
	}
	if req.CrawlIntervalSec != nil {
		if *req.CrawlIntervalSec < 60 {
			writeError(w, http.StatusBadRequest, "invalid_interval", "crawl_interval_sec must be >= 60")
			return
		}
		updates["crawl_interval_sec"] = *req.CrawlIntervalSec
	}
	if req.Kinds != nil {
		for _, k := range *req.Kinds {
			if a.registry != nil {
				if _, ok := a.registry.Lookup(k); !ok {
					writeError(w, http.StatusBadRequest, "unknown_kind",
						fmt.Sprintf("kind %q not in registry", k))
					return
				}
			}
		}
		updates["kinds"] = *req.Kinds
	}
	if req.RequiredAttributesByKind != nil {
		updates["required_attributes_by_kind"] = *req.RequiredAttributesByKind
	}
	if req.ListingPath != nil {
		updates["listing_path"] = *req.ListingPath
	}
	if req.Informal != nil {
		updates["informal"] = *req.Informal
	}
	if req.AutoApprove != nil {
		updates["auto_approve"] = *req.AutoApprove
	}
	if req.ExtractionPromptExtension != nil {
		if len(*req.ExtractionPromptExtension) > 4096 {
			writeError(w, http.StatusBadRequest, "bad_request", "extraction_prompt_extension exceeds 4096 bytes")
			return
		}
		updates["extraction_prompt_extension"] = *req.ExtractionPromptExtension
	}
	if req.FrontierEnabled != nil {
		updates["frontier_enabled"] = *req.FrontierEnabled
	}
	if len(updates) == 0 {
		writeError(w, http.StatusBadRequest, "no_fields", "request had no editable fields")
		return
	}

	if err := a.repo.Update(r.Context(), id, updates); err != nil {
		writeError(w, http.StatusInternalServerError, "update_failed", err.Error())
		return
	}
	// A crawl_interval_sec edit changes the source's cron cadence, so the
	// crawler must re-sync the per-source schedule (archive + recreate at the
	// new cadence). The handler re-derives ensure/archive from live status, so
	// this is a no-op for inactive sources.
	if req.CrawlIntervalSec != nil {
		a.notifyScheduling(r.Context(), id)
	}
	a.logSource(r, "update", id, src)

	updated, _ := a.repo.GetByID(r.Context(), id)
	writeJSON(w, http.StatusOK, updated)
}

func (a *sourcesAdmin) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	hard := r.URL.Query().Get("hard") == "true"

	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}

	if hard {
		if err := a.repo.HardDelete(r.Context(), id); err != nil {
			writeError(w, http.StatusInternalServerError, "delete_failed", err.Error())
			return
		}
	} else {
		if err := a.repo.DisableSource(r.Context(), id); err != nil {
			writeError(w, http.StatusInternalServerError, "disable_failed", err.Error())
			return
		}
	}
	// Hard delete or soft disable: the source is gone/inactive → crawler
	// archives any per-source schedule (handler tolerates a now-missing source).
	a.notifyScheduling(r.Context(), id)
	a.logSource(r, "delete", id, src)

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "hard": hard})
}

// handleVerify runs the network checks first, outside any transaction, then
// stores the report and its audit row in one short transaction.
func (a *sourcesAdmin) handleVerify(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, rep, err := a.dispatcher.Verify(r.Context(), id)
	if err != nil {
		if errors.Is(err, sourceverify.ErrNotConfigured) {
			writeError(w, http.StatusServiceUnavailable, "not_configured", err.Error())
			return
		}
		if errors.Is(err, sourceverify.ErrSourceNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "source not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "verify_failed", err.Error())
		return
	}
	runInAuditTx(w, r, func(w http.ResponseWriter, r *http.Request) {
		if err := a.dispatcher.Persist(r.Context(), src, rep); err != nil {
			// Report exists but persistence failed: return both.
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"error":  map[string]any{"code": "persist_failed", "message": err.Error()},
				"report": rep,
			})
			return
		}
		a.logSource(r, "verify", id, src)
		writeJSON(w, http.StatusOK, rep)
	})
}

func (a *sourcesAdmin) handleApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	operator := adminActor(r)
	if operator == "" {
		operator = "anonymous"
	}
	switch {
	case src.Status == domain.SourcePaused && src.DiscoveryReview == domain.DiscoveryReviewPending:
		// A source automatic discovery proposed: paused until reviewed.
		ok, err := a.repo.ApproveDiscovered(r.Context(), id, operator, time.Now().UTC())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "approve_failed", err.Error())
			return
		}
		if !ok {
			writeError(w, http.StatusConflict, "invalid_transition", "source changed while approving; reload it")
			return
		}
	case src.Status == domain.SourceVerified:
		if err := a.repo.Approve(r.Context(), id, operator, time.Now().UTC()); err != nil {
			writeError(w, http.StatusInternalServerError, "approve_failed", err.Error())
			return
		}
	default:
		writeError(w, http.StatusConflict, "invalid_transition",
			fmt.Sprintf("source must be %q, or a discovered source pending review, to approve (current: %q)",
				domain.SourceVerified, src.Status))
		return
	}
	a.notifyScheduling(r.Context(), id) // now active → crawler ensures schedule
	a.logSource(r, "approve", id, src)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": domain.SourceActive})
}

// handleReject records the rejection reason: the body's "reason" (or
// ?reason=), which the admin gate reads for the audit log too.
func (a *sourcesAdmin) handleReject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reason := adminReason(r)
	if reason == "" {
		reason = "no reason given"
	}

	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	if err := a.repo.Reject(r.Context(), id, reason); err != nil {
		writeError(w, http.StatusInternalServerError, "reject_failed", err.Error())
		return
	}
	a.logSource(r, "reject", id, src)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"id":     id,
		"status": domain.SourceRejected,
		"reason": reason,
	})
}

func (a *sourcesAdmin) handlePause(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	if err := a.repo.PauseSource(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "pause_failed", err.Error())
		return
	}
	a.notifyScheduling(r.Context(), id) // now paused → crawler archives schedule
	a.logSource(r, "pause", id, src)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": domain.SourcePaused})
}

func (a *sourcesAdmin) handleResume(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	if err := a.repo.EnableSource(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "resume_failed", err.Error())
		return
	}
	a.notifyScheduling(r.Context(), id) // now active → crawler ensures schedule
	a.logSource(r, "resume", id, src)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": domain.SourceActive})
}

// handleStop is the operator's "kill switch": permanently disables a
// source while keeping it reversible via /start. Allowed from any
// non-terminal status (pending/verifying/verified/rejected/active/
// degraded/paused/blocked); records last_stopped_at + last_stopped_by
// for audit. Already-disabled sources return 409.
func (a *sourcesAdmin) handleStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	if src.Status == domain.SourceDisabled {
		writeError(w, http.StatusConflict, "already_stopped",
			"source is already stopped; use /start to revive")
		return
	}
	operator := adminActor(r)
	if operator == "" {
		operator = "anonymous"
	}
	if err := a.repo.StopSource(r.Context(), id, operator, time.Now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, "stop_failed", err.Error())
		return
	}
	a.notifyScheduling(r.Context(), id) // now disabled → crawler archives schedule
	a.logSource(r, "stop", id, src)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": domain.SourceDisabled})
}

// handleStart reverses a stop. Requires current status == SourceDisabled
// — pause/resume covers transient holds, this path is specifically for
// reviving a stopped source.
func (a *sourcesAdmin) handleStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	if src.Status != domain.SourceDisabled {
		writeError(w, http.StatusConflict, "invalid_transition",
			fmt.Sprintf("source must be in %q to start (current: %q)", domain.SourceDisabled, src.Status))
		return
	}
	if err := a.repo.StartSource(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "start_failed", err.Error())
		return
	}
	a.notifyScheduling(r.Context(), id) // now active → crawler ensures schedule
	a.logSource(r, "start", id, src)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": domain.SourceActive})
}

// handleRescore force-recomputes a single source's freshness score +
// next_crawl_at without waiting for the next scheduler tick. The
// signals come from the crawl_signals materialized view; if the view
// has no row for this source yet (e.g. brand new source pre-first-
// refresh) we return 404 so the operator knows to wait one tick or
// trigger a verification crawl first.
//
// Tier is hard-coded to 2 (neutral) until Source.Tier ships — see
// Plan B2 follow-up.
func (a *sourcesAdmin) handleRescore(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	signals, err := a.repo.LoadSignals(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_signals_failed", err.Error())
		return
	}
	sig, ok := signals[id]
	if !ok {
		writeError(w, http.StatusNotFound, "no_signals",
			"source has no crawl_signals row yet — wait for the next refresh or trigger a crawl first")
		return
	}
	now := time.Now().UTC()
	score := freshness.Score(sig, 2, now)
	minMin := src.MinIntervalMinutes
	if minMin <= 0 {
		minMin = 15
	}
	maxMin := src.MaxIntervalMinutes
	if maxMin <= 0 {
		maxMin = 10080
	}
	next := freshness.NextCrawlAt(score, now, minMin, maxMin)
	if err := a.repo.UpdateScoreAndNextCrawl(r.Context(), id, score, next); err != nil {
		writeError(w, http.StatusInternalServerError, "update_failed", err.Error())
		return
	}
	a.logSource(r, "rescore", id, src)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"id":            id,
		"score":         score,
		"next_crawl_at": next,
	})
}

// handleCrawl is POST /admin/sources/{id}/crawl — operator-triggered
// crawl dispatch. Mirrors the crawler's SourceCrawlHandler so the SPA
// only needs the api base URL. Emits crawl.requests.v1 for the crawler
// consumer to pick up.
func (a *sourcesAdmin) handleCrawl(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "source id required")
		return
	}
	if a.dispatchCrawl == nil {
		writeError(w, http.StatusServiceUnavailable, "crawl_dispatch_unavailable",
			"crawl dispatch is not wired on this api instance")
		return
	}
	src, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	if src.Status != domain.SourceActive && src.Status != domain.SourceDegraded {
		noChange(r)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "dispatched": 0, "reason": "source not active",
			"status": src.Status, "source_id": id,
		})
		return
	}
	// The dispatch is an event to the crawler (another store): an intent row
	// first (refused without it), then the outcome.
	finish, ok := beginAudit(w, r, "source.crawl", "source", id, nil, nil)
	if !ok {
		return
	}
	n, reason, err := a.dispatchCrawl(r.Context(), id)
	if err != nil {
		finish(map[string]any{"dispatched": 0, "reason": reason})
		if reason == "backpressure" {
			w.Header().Set("Retry-After", "30")
			writeError(w, http.StatusTooManyRequests, "backpressure", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "dispatch_failed", err.Error())
		return
	}
	finish(map[string]any{"dispatched": n, "reason": reason})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "dispatched": n, "reason": reason, "source_id": id,
	})
}

// ─────────────────────────────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────────────────────────────

// requireAdmin gates the handler with adminGate.admit: a verified JWT (the
// api verifies it; nothing upstream does) with the admin role and a profile,
// issued for the operator tenancy, and the optional Keto check on that
// tenancy. See admin_gate.go for the status codes.
//
// The JS client (@stawi/auth-runtime) exposes getRoles() that parses
// the same JWT shape, so the UI self-gates symmetrically — but this
// middleware IS the security boundary.
func requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r, ok := adminGate.admit(w, r)
		if !ok {
			return
		}
		h(w, r)
	}
}

// newSourceVerifyClient is the HTTP client for source verification: public
// addresses only, with the configured request timeout.
//
// It deliberately uses the guarded public client, not Frame's
// HTTPClientManager: the URLs probed here are operator-supplied (and the
// pages they serve can redirect), so the target is untrusted. The public
// client checks the resolved IP in its dialer's Control hook, at connect
// time, for every hop including redirects. That dial-time check is the
// security boundary: it closes the DNS-rebinding window a pre-flight
// hostname check would leave open. Frame's client has no such guard.
func newSourceVerifyClient(timeoutSec int) *http.Client {
	return httpx.NewPublicClient(time.Duration(timeoutSec) * time.Second)
}

// containsRole returns true if want is in roles. Case-sensitive
// because role names in Hydra are canonical.
func containsRole(roles []string, want string) bool {
	for _, r := range roles {
		if r == want {
			return true
		}
	}
	return false
}

// errorEnvelope is the shape every admin error response follows. Plays
// nicely with Connect-style clients that expect a uniform error object.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorEnvelope{Error: errorBody{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// maxJSONBodyBytes caps every JSON request body the api decodes.
const maxJSONBodyBytes = 1 << 20

func decodeJSON(r *http.Request, dst any) error {
	body := http.MaxBytesReader(nil, r.Body, maxJSONBodyBytes)
	defer func() { _, _ = io.Copy(io.Discard, body); _ = body.Close() }()
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

// logAction records a state-changing admin call that has no richer
// before/after view: a log line plus an audit entry (action and resource
// only). resource_type is the action's prefix ("frontier_requeue" →
// "frontier").
func logAction(r *http.Request, action, resourceID string) {
	resourceType, _, _ := strings.Cut(action, "_")
	recordAudit(r, adminAudit, action, resourceType, resourceID, nil, nil)
}

// logSource audits a source change: before is the row as loaded before the
// change, after is re-read now (nil once hard-deleted).
func (a *sourcesAdmin) logSource(r *http.Request, action, id string, before *domain.Source) {
	var after *domain.Source
	if a.repo != nil {
		after, _ = a.repo.GetByID(r.Context(), id)
	}
	recordAudit(r, adminAudit, "source."+action, "source", id, adminaudit.SourceSnapshot(before), adminaudit.SourceSnapshot(after))
}
