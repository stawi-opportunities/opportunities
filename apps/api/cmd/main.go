// apps/api/cmd/main.go (full replacement)
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	// Embed the IANA tz database: the chainguard/static runtime image ships no
	// zoneinfo, and pdf_adverts profile validation loads time_zone names.
	_ "time/tzdata"

	env "github.com/caarlos0/env/v11"
	"github.com/pitabwire/frame/v3"
	frameclient "github.com/pitabwire/frame/v3/client"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/rs/xid"

	"github.com/stawi-opportunities/opportunities/apps/api/moderationapi"
	"github.com/stawi-opportunities/opportunities/pkg/analytics"
	"github.com/stawi-opportunities/opportunities/pkg/background"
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

	// CrawlDatabaseURL is the crawl database for the admin surface in the
	// split deployment (DATABASE_URL is then the product database). Empty:
	// one database holds both (dev).
	CrawlDatabaseURL string `env:"CRAWL_DATABASE_URL" envDefault:""`

	// MatchingAdminURL is the in-cluster matching service root the admin
	// re-fan/retire tool calls with the operator's JWT, e.g.
	// http://opportunities-matching.<ns>.svc. Empty disables the tool.
	MatchingAdminURL string `env:"MATCHING_ADMIN_URL" envDefault:""`

	// ProfileServiceURI is service-profile, dialled with this service's own
	// credentials for the admin payer-name review
	// (/admin/payer-reviews). The service account needs service_profile
	// profile_view and profile_update. Empty: the review answers 503.
	ProfileServiceURI string `env:"PROFILE_SERVICE_URI" envDefault:""`

	// AdminTenantID and AdminPartitionID are the operator tenancy: only a
	// verified admin token issued for this tenancy may use the admin surface
	// (an admin of any other partition, e.g. a Hire workspace, may not).
	// Required when SOURCE_ADMIN_ENABLED=true.
	AdminTenantID    string `env:"ADMIN_TENANT_ID" envDefault:""`
	AdminPartitionID string `env:"ADMIN_PARTITION_ID" envDefault:""`

	// AdminKetoNamespace and AdminKetoPermission are the mandatory
	// crawl-operator check: the operator's profile must hold the permission
	// on the operator tenancy (service_opportunities:
	// <ADMIN_TENANT_ID>/<ADMIN_PARTITION_ID>#crawl_operate). Tenancy
	// registers the namespace and maps crawl_operate to the partition's
	// owner and admin roles, so access is managed through the partition's
	// access records. ADMIN_KETO_OBJECT is optional and, when set, must be
	// that same path. The api will not start with the admin surface on and
	// no Keto authorizer (AUTHORIZATION_SERVICE_READ_URI).
	AdminKetoNamespace  string `env:"ADMIN_KETO_NAMESPACE" envDefault:"service_opportunities"`
	AdminKetoObject     string `env:"ADMIN_KETO_OBJECT" envDefault:""`
	AdminKetoPermission string `env:"ADMIN_KETO_PERMISSION" envDefault:"crawl_operate"`

	// AdminExtraResourceAudiences are further token audiences (comma-separated
	// URLs) the moderation API (OpportunitiesAdminService) accepts besides
	// OAUTH2_RESOURCE_AUDIENCE: the admin console's tokens carry the audience
	// of the manifest's audience_path, <api>/opportunities. Keto still decides
	// every call.
	AdminExtraResourceAudiences string `env:"ADMIN_EXTRA_RESOURCE_AUDIENCES" envDefault:""`

	// FlagRateLimitPerMinute caps POST /opportunities/{slug}/flag per client
	// IP per minute on each replica. 0 disables the limit.
	FlagRateLimitPerMinute int `env:"FLAG_RATE_LIMIT_PER_MINUTE" envDefault:"10"`

	// SearchBackend selects how the q text matches:
	//   tsvector — search_tsv @@ plainto_tsquery on the GIN index,
	//              ranked by lakebase_bm25 when installed, ts_rank otherwise
	//              (default; "lakebase_text" is its old name)
	//   plain    — ILIKE substrings: a sequential scan of the live rows
	// pg_search / ParadeDB is removed.
	SearchBackend string `env:"SEARCH_BACKEND" envDefault:"tsvector"`

	// AggregateCacheTTL is how long a search's match count and the facets
	// of a kind are reused before they are counted again. 0 disables.
	AggregateCacheTTL time.Duration `env:"AGGREGATE_CACHE_TTL" envDefault:"60s"`

	// RelatedMinSimilarity is the cosine similarity (0..1) a listing needs to
	// appear among a listing's similar ones: raise it to show fewer, closer
	// matches. Calibrated on the fixture catalogue (see related_test).
	RelatedMinSimilarity float64 `env:"RELATED_MIN_SIMILARITY" envDefault:"0.55"`

	// HTTPTimeoutSec controls outbound HTTP timeout for the
	// source-verifier (reachability probes, dry runs). Sane default of
	// 15s keeps verification responsive even when the target is slow.
	HTTPTimeoutSec int `env:"HTTP_TIMEOUT_SEC" envDefault:"15"`

	// UserAgent is the User-Agent header the verifier, dry runs and recipe
	// tests send: the crawler's own honest identity with its contact URL.
	UserAgent string `env:"USER_AGENT" envDefault:"opportunities-bot/2.0 (+https://stawicv.com)"`

	// ReliefWebAppName is the appname ReliefWeb approved (the crawler's
	// RELIEFWEB_APPNAME): admin dry runs of ReliefWeb sources send it as
	// the crawler does.
	ReliefWebAppName string `env:"RELIEFWEB_APPNAME" envDefault:""`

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

	// Frame service — pulls in DatastoreManager which gives us the
	// CNPG pool the rest of the platform uses, and serves the mux below
	// (svc.Run) with the /livez, /readyz and /healthz probes beside it.
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)

	// Setup Job only (argv setup / DO_SETUP): publish the service_opportunities
	// permission manifest and the Stawi CV admin manifest to tenancy, then
	// exit. The api owns that namespace (service account opportunities_api).
	// It migrates nothing: matching's setup owns the product schema, the
	// moderation tables included.
	if frame.ShouldRunSetup(&cfg) {
		sd := moderationapi.ServiceDescriptor()
		svc.Init(ctx, frame.WithPermissionRegistration(sd), frame.WithAdminRegistration(sd))
		if err := svc.RunSetupForProcess(ctx, &cfg); err != nil {
			log.WithError(err).Fatal("api: setup plan failed")
		}
		log.Info("api: setup complete (permissions + admin manifest)")
		return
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
	var backgroundLoops []background.Loop
	if loader != nil {
		if err := loader.Start(ctx); err != nil {
			log.WithError(err).Fatal("definitions: loader start failed")
		}
		reg, err = opportunity.LoadFromDefinitions(ctx, loader)
		if err != nil {
			log.WithError(err).Fatal("definitions: registry load failed")
		}
		log.WithField("kinds", reg.Known()).Info("opportunity registry: loaded from R2 definitions")
		backgroundLoops = append(backgroundLoops, loader.Loop())
	} else {
		log.Warn("definitions: R2 not configured; falling back to OpportunityKindsDir")
		reg, err = opportunity.LoadFromDir(cfg.OpportunityKindsDir)
		if err != nil {
			log.WithError(err).Fatal("opportunity registry: load failed")
		}
		log.WithField("kinds", reg.Known()).Info("opportunity registry: loaded from disk")
	}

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
	if cfg.AggregateCacheTTL > 0 {
		aggs := newAggregateCache(cfg.AggregateCacheTTL)
		svc.AddCleanupMethod(func(context.Context) { _ = aggs.Close() })
		jm.withAggregateCache(aggs)
	}
	log.WithField("search_backend", jm.searchBackend).
		WithField("aggregate_cache_ttl", cfg.AggregateCacheTTL.String()).
		Info("api: opportunities backend = postgres")

	// Readiness pings the pool; liveness checks nothing external, so a
	// database outage drains replicas instead of restarting them.
	svc.AddHealthCheck(newDBReadiness(func(ctx context.Context) (*sql.DB, error) { return jm.sqlDB(ctx, true) }))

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
	if analyticsClient != nil {
		backgroundLoops = append(backgroundLoops, analyticsClient.Loop())
	}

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

	// Flat /api/* endpoints. Search results are post-decorated
	// with view/apply counters when Valkey is configured.
	// Canonical public gateway prefix is /opportunities (not /jobs).
	// Handler paths remain under /api/* after strip_prefix.
	//
	// Every anonymous public read carries Cache-Control with s-maxage, so
	// Cloudflare answers repeats of a URL without reaching the api.
	registerPublicReads(mux, jm, reg, countersClient, withRelatedMinSimilarity(cfg.RelatedMinSimilarity))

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
	if err := configureAdminGate(ctx, svc.SecurityManager(), &cfg.ConfigurationDefault, adminGateOptions{
		Enabled: cfg.SourceAdminEnabled, TenantID: cfg.AdminTenantID, PartitionID: cfg.AdminPartitionID,
		KetoNamespace: cfg.AdminKetoNamespace, KetoObject: cfg.AdminKetoObject, KetoPermission: cfg.AdminKetoPermission,
	}); err != nil {
		log.WithError(err).Fatal("api: admin gate")
	}

	if cfg.SourceAdminEnabled && strings.TrimSpace(cfg.CrawlDatabaseURL) == "" {
		log.Warn("api: CRAWL_DATABASE_URL unset; the admin surface uses DATABASE_URL for crawl tables (single-database mode). In the split deployment settings written here would never reach the crawl workers")
	}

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
		// idempotency key shape the crawler's Trustage endpoint uses. The
		// crawl queue-depth admitter is wired in registerSourcesAdmin,
		// where the crawl pool exists.
		dispatchCrawl := func(emitCtx context.Context, sourceID string) (int, string, error) {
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
		registerPayerReviewsAdmin(mux, payerReviewProfiles(ctx, &cfg))
		registerManagedAdmin(mux, newMatchingAdminProxy(ctx, cfg.MatchingAdminURL))
	}

	// Report-a-listing is public on every api; only its triage routes
	// follow SOURCE_ADMIN_ENABLED.
	flagLimiter, err := newFlagRateLimiter(cfg.FlagRateLimitPerMinute, time.Minute)
	if err != nil {
		log.WithError(err).Fatal("api: flag rate limiter")
	}
	svc.AddCleanupMethod(flagLimiter.Close)
	registerFlagsAdmin(ctx, mux, jm, pool.DB, flagLimiter, svc.SecurityManager(), cfg.SourceAdminEnabled)
	if cfg.SourceAdminEnabled {
		mountModerationAPI(ctx, mux, svc, pool, &cfg)
	}
	registerPostRoutes(ctx, mux, jobqueue.New(pool.DB), svc.SecurityManager())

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

	// Frame owns the server: its timeouts (HTTP_SERVER_*: read-header 5s,
	// read 30s, idle 90s, no write timeout so long admin handlers finish),
	// SIGTERM drain (readiness fails first, in-flight requests complete) and
	// the probe endpoints.
	svc.Init(ctx, frame.WithHTTPHandler(mux), background.Option(backgroundLoops...))
	log.WithField("port", cfg.ServerPort).Info("API server listening")
	if err := svc.Run(ctx, cfg.ServerPort); err != nil && !errors.Is(err, context.Canceled) {
		log.WithError(err).Fatal("api: server exited")
	}
}

// registerPublicReads mounts the anonymous public read endpoints, each with
// its cache policy.
func registerPublicReads(mux *http.ServeMux, jm *jobsPostgres, reg *opportunity.Registry, ct *counters.Counters, relatedOpts ...relatedOption) {
	mux.HandleFunc("GET /api/search", publicCache(listingCache, searchHandler(jm, reg, ct)))
	// Canonical opportunity detail/list paths.
	mux.HandleFunc("GET /api/opportunities/{id}", publicCache(detailCache, jobByIDHandler(jm)))
	mux.HandleFunc("GET /api/opportunities/{id}/related", publicCache(detailCache, relatedHandler(jm, relatedOpts...)))
	mux.HandleFunc("GET /api/opportunities/top", publicCache(listingCache, topHandler(jm)))
	mux.HandleFunc("GET /api/opportunities/latest", publicCache(listingCache, latestHandler(jm)))

	mux.HandleFunc("GET /api/categories/{slug}/opportunities", publicCache(listingCache, categoryJobsHandler(jm)))
	// Legacy /api/jobs/* aliases (compat during SPA cutover).
	mux.HandleFunc("GET /api/jobs/{id}", publicCache(detailCache, jobByIDHandler(jm)))
	mux.HandleFunc("GET /api/jobs/{id}/related", publicCache(detailCache, relatedHandler(jm, relatedOpts...)))
	mux.HandleFunc("GET /api/jobs/top", publicCache(listingCache, topHandler(jm)))
	mux.HandleFunc("GET /api/jobs/latest", publicCache(listingCache, latestHandler(jm)))

	mux.HandleFunc("GET /api/categories", publicCache(listingCache, categoriesHandler(jm, reg)))
	mux.HandleFunc("GET /api/categories/{slug}/jobs", publicCache(listingCache, categoryJobsHandler(jm)))
	mux.HandleFunc("GET /api/stats", publicCache(statsCache, jobStatsHandler(jm)))
	// The sitemap sets its own hour-long policy.
	mux.HandleFunc("GET /api/sitemap/opportunities", sitemapHandler(jm))
	mux.HandleFunc("GET /api/feed", countryKeyedCache(listingCache, feedHandler(jm)))
	mux.HandleFunc("GET /api/feed/tier", publicCache(listingCache, feedTierHandler(jm)))
	// One company's open Hire jobs, plus the script and iframe that render
	// them on an employer site. CORS and frame-ancestors stay on those
	// routes (registerEmbed); the reads above are unchanged.
	registerEmbed(mux, jm)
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
