// apps/api/cmd/main.go (full replacement)
package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	env "github.com/caarlos0/env/v11"
	"github.com/pitabwire/frame/v3"
	frameclient "github.com/pitabwire/frame/v3/client"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/rs/xid"

	"github.com/stawi-opportunities/opportunities/pkg/analytics"
	"github.com/stawi-opportunities/opportunities/pkg/counters"
	"github.com/stawi-opportunities/opportunities/pkg/definitions"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

type apiConfig struct {
	// Embed Frame's ConfigurationDefault so DATABASE_URL is parsed by
	// the same path the worker and crawler use. Frame's
	// WithDatastore() reads from this struct via the FrameConfig
	// adapter exposed below.
	fconfig.ConfigurationDefault

	ServerPort string `env:"SERVER_PORT" envDefault:":8082"`

	// DatabaseURL is the CNPG pooler-rw connection string.
	DatabaseURL string `env:"DATABASE_URL" envDefault:""`

	AnalyticsBaseURL  string `env:"ANALYTICS_BASE_URL"   envDefault:""`
	AnalyticsOrg      string `env:"ANALYTICS_ORG"        envDefault:"default"`
	AnalyticsUsername string `env:"ANALYTICS_USERNAME"   envDefault:""`
	AnalyticsPassword string `env:"ANALYTICS_PASSWORD"   envDefault:""`

	// OpportunityKindsDir is the directory holding the opportunity-kinds YAML
	// registry. Mounted as a ConfigMap in production at this path.
	OpportunityKindsDir string `env:"OPPORTUNITY_KINDS_DIR" envDefault:"/etc/opportunity-kinds"`

	// SourceAdminEnabled gates the /admin/sources/* endpoints. Defaults
	// off so plain api deployments (no DB credentials) keep working
	// unchanged. Set to true in clusters where api should also serve
	// the source-management surface. Cloud Run product deploys keep this false.
	SourceAdminEnabled bool `env:"SOURCE_ADMIN_ENABLED" envDefault:"false"`

	// FlagRateLimitPerMinute caps POST /opportunities/{slug}/flag per client
	// IP per minute on each replica. 0 disables the limit.
	FlagRateLimitPerMinute int `env:"FLAG_RATE_LIMIT_PER_MINUTE" envDefault:"10"`

	// SearchBackend selects full-text ranking implementation:
	//   lakebase_text — tsvector + lakebase_bm25 ranking when available; ts_rank otherwise
	//   plain         — filter/browse only (ILIKE fallback for non-empty q)
	// pg_search / ParadeDB is removed; all environments use search_tsv.
	SearchBackend string `env:"SEARCH_BACKEND" envDefault:"lakebase_text"`

	// HTTPTimeoutSec controls outbound HTTP timeout for the
	// source-verifier (reachability + robots probes). Sane default of
	// 15s keeps verification responsive even when the target is slow.
	HTTPTimeoutSec int `env:"HTTP_TIMEOUT_SEC" envDefault:"15"`

	// UserAgent is the User-Agent header the verifier sends on
	// reachability and robots.txt probes.
	UserAgent string `env:"USER_AGENT" envDefault:"stawi-source-verifier/1.0"`

	// ValkeyURL points at the platform Valkey instance. Used by the
	// view + apply counters and the /opportunities/{slug}/stats
	// endpoint. Empty disables the counters surface — the analytics
	// log path keeps working unchanged.
	ValkeyURL string `env:"VALKEY_URL" envDefault:""`

	// R2 is used only for editable definitions on this service. Opportunity
	// records and raw crawl payloads are read from PostgreSQL.
	R2AccountID       string `env:"R2_ACCOUNT_ID" envDefault:""`
	R2AccessKeyID     string `env:"R2_ACCESS_KEY_ID" envDefault:""`
	R2SecretAccessKey string `env:"R2_SECRET_ACCESS_KEY" envDefault:""`
	R2ContentBucket   string `env:"R2_CONTENT_BUCKET" envDefault:"product-opportunities-content"`
}

func main() {
	ctx := context.Background()
	log := util.Log(ctx)

	// Load the config with OIDC discovery and the JWKS so the main Frame
	// service's SecurityManager can verify tokens (the flag route needs it).
	// A discovery outage must not take the public read surface down: fall
	// back to the plain env parse, which leaves the flag route answering 503.
	cfg, err := oidcboot.Load[apiConfig](ctx)
	if err != nil {
		log.WithError(err).Error("api: OIDC discovery failed; POST /opportunities/{slug}/flag will answer 503")
		cfg = apiConfig{}
		if perr := env.Parse(&cfg); perr != nil {
			log.WithError(perr).Fatal("api: parse config failed")
		}
	}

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

	// Frame service — pulls in DatastoreManager which gives us the
	// CNPG pool the rest of the platform uses. HTTP serving
	// stays in the existing http.Server below; Frame's HTTP handler is
	// not registered because the api owns its own mux + middleware.
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)

	// Subscribe to definitions.changed.v1 broadcasts so this replica
	// picks up admin edits within seconds (vs. the 5-min refresh tick).
	// On kind events the rebuild callback live-swaps the registry —
	// readers see either old or new state, never a half-built map.
	if loader != nil {
		rebuild := func(ctx context.Context) error {
			fresh, err := opportunity.LoadFromDefinitions(ctx, loader)
			if err != nil {
				return err
			}
			reg.Replace(fresh)
			return nil
		}
		svc.Init(ctx, frame.WithRegisterEvents(definitions.NewBroadcastConsumer(loader, rebuild)))
		if mgr := svc.EventsManager(); mgr != nil {
			mgr.SetStrict(false)
		}
		log.WithField("topic", eventsv1.TopicDefinitionsChanged).Info("definitions: broadcast consumer wired")
	}

	// PostgreSQL is the authoritative opportunity read backend.
	pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	if pool == nil {
		log.Fatal("api: DATABASE_URL required")
	}
	jm := newJobsPostgres(pool.DB).withSearchBackend(cfg.SearchBackend)
	log.WithField("search_backend", cfg.SearchBackend).Info("api: opportunities backend = postgres")

	// Frame-managed HTTP client (OTEL trace propagation + retry policy)
	// for analytics.
	frameHTTPClient := frameclient.NewHTTPClient(ctx,
		frameclient.WithHTTPTraceRequests(),
	)

	analyticsClient := analytics.New(analytics.Config{
		BaseURL:    cfg.AnalyticsBaseURL,
		Org:        cfg.AnalyticsOrg,
		Username:   cfg.AnalyticsUsername,
		Password:   cfg.AnalyticsPassword,
		HTTPClient: frameHTTPClient,
	})
	// Ship what is still buffered when the service stops.
	svc.AddCleanupMethod(func(ctx context.Context) { closeWithin(ctx, analyticsClient, analyticsCloseBound) })

	// Counters (Valkey-backed view + apply counts). nil when ValkeyURL
	// is empty — every counter call becomes a no-op so the api still
	// serves the search/detail surface without Valkey wired.
	countersClient, err := counters.NewClient(cfg.ValkeyURL)
	if err != nil {
		log.WithError(err).Warn("api: counters init failed; view/apply counters disabled")
		countersClient = nil
	}
	if countersClient != nil {
		log.Info("api: view/apply counters enabled")
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, req *http.Request) {
		total, err := jm.Count(req.Context(), nil)
		status := "ok"
		if err != nil {
			status = "degraded"
			total = -1
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":     status,
			"total_jobs": total,
		})
	})

	// Flat /api/* endpoints. Search results are post-decorated
	// with view/apply counters when Valkey is configured.
	// Canonical public gateway prefix is /opportunities (not /jobs).
	// Handler paths remain under /api/* after strip_prefix.
	mux.HandleFunc("GET /api/search", searchHandler(jm, reg, countersClient))
	// Canonical opportunity detail/list paths.
	mux.HandleFunc("GET /api/opportunities/{id}", jobByIDHandler(jm))
	mux.HandleFunc("GET /api/opportunities/{id}/related", relatedHandler(jm))
	mux.HandleFunc("GET /api/opportunities/top", topHandler(jm))
	mux.HandleFunc("GET /api/opportunities/latest", latestHandler(jm))

	mux.HandleFunc("GET /api/categories/{slug}/opportunities", categoryJobsHandler(jm))
	// Legacy /api/jobs/* aliases (compat during SPA cutover).
	mux.HandleFunc("GET /api/jobs/{id}", jobByIDHandler(jm))
	mux.HandleFunc("GET /api/jobs/{id}/related", relatedHandler(jm))
	mux.HandleFunc("GET /api/jobs/top", topHandler(jm))
	mux.HandleFunc("GET /api/jobs/latest", latestHandler(jm))

	mux.HandleFunc("GET /api/categories", categoriesHandler(jm, reg))
	mux.HandleFunc("GET /api/categories/{slug}/jobs", categoryJobsHandler(jm))
	mux.HandleFunc("GET /api/stats", jobStatsHandler(jm))
	mux.HandleFunc("GET /api/sitemap/opportunities", sitemapHandler(jm))
	mux.HandleFunc("GET /api/feed", feedHandler(jm))
	mux.HandleFunc("GET /api/feed/tier", feedTierHandler(jm))

	// Per-slug stats — Valkey-backed view + apply counters. Public,
	// no auth. When Valkey is not configured the response is the
	// well-formed all-zero shape (callers can branch on that).
	mux.HandleFunc("GET /opportunities/{slug}/stats", statsHandler(countersClient))

	// Source-management admin surface. Optional: only wired when the
	// operator opts in via SOURCE_ADMIN_ENABLED=true and the cluster
	// supplies Frame's database config (POSTGRES_*). The handlers run
	// the source-level verifier (reachability + robots + sample
	// extraction) and own the pending → verified → active lifecycle.
	// The flag-triage routes follow the same toggle (see below).
	if cfg.SourceAdminEnabled {
		// Source lifecycle mutations emit sources.scheduling.changed.v1 so the
		// crawler creates/archives the per-source Trustage crawl schedule. The
		// api otherwise registers no events surface, so wire the events plugin
		// here (this registers the shared events-queue publisher Emit targets,
		// mirroring how crawler/worker register publishers) and thread a
		// best-effort emit function into the source-admin handlers.
		svc.Init(ctx, frame.WithRegisterEvents())
		if mgr := svc.EventsManager(); mgr != nil {
			mgr.SetStrict(false)
		}
		emitSchedulingChanged := func(emitCtx context.Context, sourceID string) {
			mgr := svc.EventsManager()
			if mgr == nil {
				return
			}
			env := eventsv1.NewEnvelope(eventsv1.TopicSourceSchedulingChanged,
				eventsv1.SourceSchedulingChangedV1{SourceID: sourceID})
			if err := mgr.Emit(emitCtx, eventsv1.TopicSourceSchedulingChanged, env); err != nil {
				util.Log(emitCtx).WithError(err).WithField("source_id", sourceID).
					Warn("source admin: scheduling-changed emit failed")
			}
		}
		// Operator crawl kick: emit crawl.requests.v1 with the same
		// idempotency key shape the crawler's Trustage endpoint uses.
		// Optional queue-depth admitter when the job_ingest_queue table exists.
		queueStore := jobqueue.New(pool.DB)
		admit := jobqueue.NewCapacityAdmitter(queueStore, 50_000, 15*time.Minute, nil)
		dispatchCrawl := func(emitCtx context.Context, sourceID string) (int, string, error) {
			granted, _ := admit.Admit(emitCtx, eventsv1.TopicCrawlRequests, 1)
			if granted < 1 {
				return 0, "backpressure", fmt.Errorf("ingest queue at capacity; retry shortly")
			}
			mgr := svc.EventsManager()
			if mgr == nil {
				return 0, "events_unavailable", fmt.Errorf("events manager unavailable")
			}
			now := time.Now().UTC()
			tickMinute := now.Truncate(time.Minute).Format(time.RFC3339)
			env := eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID:      xid.New().String(),
				SourceID:       sourceID,
				IdempotencyKey: fmt.Sprintf("%s:%s", sourceID, tickMinute),
				ScheduledAt:    now,
				Mode:           "auto",
				Attempt:        1,
			})
			if err := mgr.Emit(emitCtx, eventsv1.TopicCrawlRequests, env); err != nil {
				return 0, "emit_failed", err
			}
			return 1, "", nil
		}
		generateRecipe := func(emitCtx context.Context, sourceID string, sampleURLs []string, reason string) error {
			mgr := svc.EventsManager()
			if mgr == nil {
				return fmt.Errorf("events manager unavailable")
			}
			env := eventsv1.NewEnvelope(eventsv1.TopicRecipeGenerate, eventsv1.RecipeGenerateV1{
				SourceID:   sourceID,
				SampleURLs: sampleURLs,
				Reason:     reason,
				Attempt:    1,
			})
			return mgr.Emit(emitCtx, eventsv1.TopicRecipeGenerate, env)
		}
		registerSourcesAdmin(ctx, mux, &cfg, reg, loader, emitSchedulingChanged, dispatchCrawl, generateRecipe)
	}

	// Report-a-listing is public on every api; only its triage routes
	// follow SOURCE_ADMIN_ENABLED.
	flagLimiter, err := newFlagRateLimiter(cfg.FlagRateLimitPerMinute, time.Minute)
	if err != nil {
		log.WithError(err).Fatal("api: flag rate limiter")
	}
	svc.AddCleanupMethod(flagLimiter.Close)
	registerFlagsAdmin(ctx, mux, jm, pool.DB, flagLimiter, svc.SecurityManager(), cfg.SourceAdminEnabled)

	mux.HandleFunc("GET /admin/variants/rejected", requireAdmin(variantsRejectedHandler(pool.DB)))

	// Analytics beacon — view path. Increments the Valkey counters
	// (atomic INCR + 24h-windowed key with TTL) AND ships an
	// OpenObserve event so analytics queries can dedup by profile_id
	// downstream. Both writes are best-effort; the response is always
	// 204 so a slow Valkey can't add user-facing latency.
	beaconCt := newBeaconCounters(ctx, countersClient, svc.WorkManager())
	mux.HandleFunc("OPTIONS /opportunities/{slug}/view", corsBeaconPreflight)
	mux.HandleFunc("POST /opportunities/{slug}/view", viewBeaconHandler(analyticsClient, beaconCt))
	// Legacy beacons.
	mux.HandleFunc("OPTIONS /jobs/{slug}/view", corsBeaconPreflight)
	mux.HandleFunc("POST /jobs/{slug}/view", viewBeaconHandler(analyticsClient, beaconCt))

	// Mirror beacon for the apply surface. The redirect service
	// (or the UI when it owns the apply click) fires this on every
	// /r/{slug} hit so the apply count tracks alongside the view
	// count. Auth is optional; the JWT (when present) attributes the
	// apply to a profile_id in OpenObserve.
	mux.HandleFunc("OPTIONS /opportunities/{slug}/apply", corsBeaconPreflight)
	mux.HandleFunc("POST /opportunities/{slug}/apply", applyBeaconHandler(analyticsClient, beaconCt))

	// Bound slow clients (slowloris). No WriteTimeout: some admin handlers
	// run long and Cloud Run already caps request duration.
	srv := &http.Server{
		Addr:              cfg.ServerPort,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	go func() {
		log.WithField("port", cfg.ServerPort).Info("API server listening")
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.WithError(err).Fatal("http server exited")
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Info("shutting down API")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Info("API stopped")
}

// analyticsCloseBound caps the final analytics flush on shutdown. Frame hands
// cleanup methods a context with no deadline, so without this a hung ingest
// endpoint would stall service stop until the orchestrator kills the pod. It
// is an in-process shutdown cap, not a peer-call budget.
const analyticsCloseBound = 5 * time.Second

// flushCloser is what closeWithin needs from the analytics client.
type flushCloser interface{ Close(context.Context) error }

// closeWithin closes c with ctx's deadline or bound, whichever is sooner, and
// logs a failure instead of returning it (shutdown carries on regardless).
func closeWithin(ctx context.Context, c flushCloser, bound time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	if err := c.Close(ctx); err != nil {
		util.Log(ctx).WithError(err).Warn("api: closing analytics on shutdown failed; buffered events lost")
	}
}

// hashIP returns an opaque, one-way hash of the client IP (see clientIP),
// or "" when the address is unknown.
func hashIP(req *http.Request) string {
	ip := clientIP(req)
	if ip == unknownClient {
		return ""
	}
	sum := sha256.Sum256([]byte(ip))
	return hex.EncodeToString(sum[:12])
}

// profileIDFromJWT extracts the sub claim from a Bearer token WITHOUT
// verifying it (the edge gateway does not verify tokens either). Anyone can
// forge this value: use it only for analytics or audit-log attribution, never
// for an authorization or trust decision — use httpmw.NewCandidateAuth.
func profileIDFromJWT(req *http.Request) string {
	auth := req.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	token := auth[len("Bearer "):]
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return claims.Sub
}

// parseLimit shared by endpoints_v2.go handlers.
func parseLimit(s string, def, max int) int {
	if s == "" {
		return def
	}
	v := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return def
		}
		v = v*10 + int(c-'0')
	}
	if v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}
