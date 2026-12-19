package config

import (
	"time"

	fconfig "github.com/pitabwire/frame/v3/config"

	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// CrawlerConfig embeds Frame's ConfigurationDefault to get database, logging,
// telemetry, HTTP server, worker pool, events, and security configuration for
// free. Crawler-specific fields are added on top.
type CrawlerConfig struct {
	fconfig.ConfigurationDefault

	SeedsDir string `env:"SEEDS_DIR" envDefault:"/seeds"`

	// AutoPauseRecoveryEnabled runs, in the setup Job, the one-time audited
	// recovery of sources the crawler paused on its own for a cause that is
	// gone (robots.txt unreachable, an unregistered engine, a cluster DNS
	// failure): see service.AutoPauseRecovery. It ran with v8.3.27/v8.3.28
	// and is off by default since: it never resumes a source twice, so it
	// cannot undo a later outage, and the failure breaker no longer pauses
	// for one (infra_unavailable back-off, one failure per run, the
	// mass-failure valve). AutoPauseRecoverySpacing separates the resumed
	// sources' next crawls.
	AutoPauseRecoveryEnabled bool          `env:"AUTO_PAUSE_RECOVERY_ENABLED" envDefault:"false"`
	AutoPauseRecoverySpacing time.Duration `env:"AUTO_PAUSE_RECOVERY_SPACING" envDefault:"3m"`

	// HowToApplyRetryEnabled runs, in the setup Job, the audited campaign
	// that returns listings the how-to-apply peel gave up on to its backlog
	// (howtoapply.RetryCampaign), at most HowToApplyRetryLimit per run. One
	// campaign (HowToApplyRetryCampaign) re-queues a listing once, so a
	// re-run does nothing; a new campaign name re-queues what failed since.
	HowToApplyRetryEnabled  bool   `env:"HOW_TO_APPLY_RETRY_GIVEN_UP_ENABLED" envDefault:"true"`
	HowToApplyRetryCampaign string `env:"HOW_TO_APPLY_RETRY_GIVEN_UP_CAMPAIGN" envDefault:"2026-12-given-up"`
	HowToApplyRetryLimit    int    `env:"HOW_TO_APPLY_RETRY_GIVEN_UP_LIMIT" envDefault:"12000"`

	// The failure breaker's mass-failure valve: when more than
	// CRAWL_MASS_FAILURE_PERCENT of the sources with a crawl outcome in the
	// last CRAWL_MASS_FAILURE_WINDOW are failing (and at least
	// CRAWL_MASS_FAILURE_MIN_SOURCES had one), the fault is taken to be ours
	// and no source is paused; the crawl.source.health.total metric counts
	// event "pause_suppressed_mass_failure". 0 percent disables the valve.
	CrawlMassFailurePercent    float64       `env:"CRAWL_MASS_FAILURE_PERCENT" envDefault:"30"`
	CrawlMassFailureWindow     time.Duration `env:"CRAWL_MASS_FAILURE_WINDOW" envDefault:"1h"`
	CrawlMassFailureMinSources int           `env:"CRAWL_MASS_FAILURE_MIN_SOURCES" envDefault:"10"`

	// Source discovery (pkg/sourcediscovery): POST /admin/sources/discovery/run
	// (Trustage, definitions/trustage/sources-discovery.json) starts one
	// bounded run that proposes ATS boards and employer career sites as
	// paused sources pending review. Disabled: the endpoint answers skipped.
	SourceDiscoveryEnabled bool `env:"SOURCE_DISCOVERY_ENABLED" envDefault:"true"`
	// Per run: ATS platforms scanned, boards sampled per platform, country
	// domains searched, employer sites checked, and sources proposed at
	// most (the review queue grows by no more than that a day).
	SourceDiscoveryPlatformsPerRun int `env:"SOURCE_DISCOVERY_PLATFORMS_PER_RUN" envDefault:"3"`
	SourceDiscoveryMaxTenants      int `env:"SOURCE_DISCOVERY_MAX_TENANTS" envDefault:"100"`
	SourceDiscoveryTLDsPerRun      int `env:"SOURCE_DISCOVERY_TLDS_PER_RUN" envDefault:"3"`
	SourceDiscoveryMaxProposals    int `env:"SOURCE_DISCOVERY_MAX_PROPOSALS" envDefault:"25"`
	SourceDiscoveryMaxSites        int `env:"SOURCE_DISCOVERY_MAX_SITES" envDefault:"150"`
	// Politeness: Common Crawl index requests are spaced CCInterval apart
	// (one at a time); requests to any other host HostInterval apart.
	SourceDiscoveryCCInterval   time.Duration `env:"SOURCE_DISCOVERY_CC_INTERVAL" envDefault:"3s"`
	SourceDiscoveryHostInterval time.Duration `env:"SOURCE_DISCOVERY_HOST_INTERVAL" envDefault:"2s"`
	SourceDiscoveryEmployers    string        `env:"SOURCE_DISCOVERY_EMPLOYERS_FILE" envDefault:"/etc/source-discovery/employers.json"`

	UserAgent      string `env:"USER_AGENT" envDefault:"opportunities-bot/2.0 (+https://stawicv.com)"`
	HTTPTimeoutSec int    `env:"HTTP_TIMEOUT_SEC" envDefault:"20"`
	// HonourCrawlDelay makes every outbound crawl fetch read the host's
	// robots.txt for its Crawl-delay, a politeness hint that spaces requests
	// to the host. robots.txt does not gate crawling (owner's decision,
	// 2026-12-09). Off only for tests against local fixtures.
	HonourCrawlDelay bool `env:"CRAWL_HONOUR_CRAWL_DELAY" envDefault:"true"`

	// USAJOBS Search API credentials (owner-registered, free, at
	// developer.usajobs.gov): the key and the contact email registered with
	// it. The usajobs-search stock recipe names the key by reference
	// ({{secret:usajobs_api_key}}); the HTTP client sends it to
	// data.usajobs.gov only, with the email as User-Agent as USAJOBS
	// requires. Unset: a USAJOBS source sends nothing and waits in
	// authorization_pending. Secrets: from the cluster secret, never seeds.
	USAJobsAPIKey       string `env:"USAJOBS_API_KEY" envDefault:""`
	USAJobsContactEmail string `env:"USAJOBS_CONTACT_EMAIL" envDefault:""`

	// ReliefWebAppName is the appname ReliefWeb approved for the crawler
	// (an application identifier, not a secret). The HTTP client sets it on
	// every request to ReliefWeb's jobs API (api.reliefweb.int/v2/jobs);
	// unset, a ReliefWeb source sends nothing and waits in
	// authorization_pending.
	ReliefWebAppName string `env:"RELIEFWEB_APPNAME" envDefault:""`

	// InferenceTimeoutSec bounds a single LLM call (extraction / recipe
	// synthesis). It must be far larger than HTTPTimeoutSec: page fetches want
	// to fail fast, but an LLM generating full JSON from a long page routinely
	// takes 10–60s. Reusing the 20s page-fetch client here silently timed out
	// every real extraction ("Client.Timeout exceeded while awaiting headers").
	InferenceTimeoutSec int `env:"INFERENCE_TIMEOUT_SEC" envDefault:"120"`

	// HowToApplyInline peels how_to_apply with a synchronous model call for
	// every accepted listing during crawl (HOW_TO_APPLY_INLINE). Off by
	// default: under crawl volume it floods the shared GPU and starves
	// user-facing chat and matching. The scheduled how-to-apply backfill
	// (POST /admin/how-to-apply/backfill) peels stored rows at a bounded rate.
	HowToApplyInline bool `env:"HOW_TO_APPLY_INLINE" envDefault:"false"`
	// InferenceMaxConcurrency caps simultaneous chat calls this process makes
	// to the inference back-end (INFERENCE_MAX_CONCURRENCY). Callers beyond
	// the cap wait for a slot (or their ctx) instead of queueing on the model
	// server, where they would time out and waste GPU work. 0 disables.
	// The in-cluster vLLM runs 8 sequences at once (--max-num-seqs=8) and
	// is shared with user-facing matching (#260), so the default stays 2;
	// segment peels are short (~20 output tokens), so a deployment may raise
	// it once INFERENCE_PRIORITY_ENABLED lets matching overtake crawling.
	InferenceMaxConcurrency int `env:"INFERENCE_MAX_CONCURRENCY" envDefault:"2"`
	// InferencePriority is the vLLM scheduling priority of this process's
	// chat calls (INFERENCE_PRIORITY; lower runs first). Crawling is
	// background work, so user-facing matching calls overtake it.
	InferencePriority int `env:"INFERENCE_PRIORITY" envDefault:"10"`
	// InferencePriorityEnabled (INFERENCE_PRIORITY_ENABLED) sends
	// InferencePriority to vLLM. Turn it on only once vLLM runs
	// --scheduling-policy=priority.
	InferencePriorityEnabled bool `env:"INFERENCE_PRIORITY_ENABLED" envDefault:"false"`

	// RecipeBackfillLimit caps how many recipe-less sources the backfill cron
	// enqueues for generation per run. Each generation makes several LLM calls,
	// so enqueuing all sources at once bursts past a shared inference tier's
	// rate limit. Keep this small (e.g. 2–3) on a rate-limited tier so
	// generation paces under the cap; raise it with in-cluster/high-tier
	// inference. The cron fires every 15 min, so N here ≈ N recipes per 15 min.
	RecipeBackfillLimit int `env:"RECIPE_BACKFILL_LIMIT" envDefault:"25"`

	// HowToApplyBackfillLimit caps rows peeled per backfill tick, whether the
	// Trustage tick (POST /admin/how-to-apply/backfill) or the in-process
	// loop. Each row is at most one short chat call (the model answers with
	// segment numbers; text with no sign of instructions needs none).
	HowToApplyBackfillLimit int `env:"HOW_TO_APPLY_BACKFILL_LIMIT" envDefault:"50"`
	// HowToApplyBackfillConcurrency is how many rows a tick peels at once.
	// The default is one below INFERENCE_MAX_CONCURRENCY, so a draining
	// backfill leaves a slot of this process to recipe generation; lower it
	// to leave GPU room for user-facing chat.
	HowToApplyBackfillConcurrency int `env:"HOW_TO_APPLY_BACKFILL_CONCURRENCY" envDefault:"1"`
	// HowToApplyBackfillInterval runs the backfill inside the crawler: a full
	// tick starts the next one at once (draining the backlog), otherwise the
	// loop waits this long. 0 disables it, leaving only the Trustage tick.
	// Rows are leased, so replicas and the Trustage tick never peel a row
	// twice; each replica runs its own loop, within its own inference cap.
	HowToApplyBackfillInterval time.Duration `env:"HOW_TO_APPLY_BACKFILL_INTERVAL" envDefault:"1m"`

	// CrawlOverdueBatch caps how many overdue sources the catch-up sweep
	// (POST /admin/sources/crawl-overdue) dispatches per tick. The sweep
	// only sees sources ≥1h past due — ticks the per-source schedules
	// already lost — so the batch mostly matters when recovering from an
	// outage, where it paces the backlog through the backpressure gate.
	CrawlOverdueBatch int `env:"CRAWL_OVERDUE_BATCH" envDefault:"25"`

	// Resumable bounded-slice crawling (crawl_runs state machine). A crawl is
	// driven in slices that end after CrawlSliceMaxPages pages OR
	// CrawlSliceMaxSeconds seconds — whichever first — then the handler
	// self-re-enqueues a backpressure-gated continuation. This keeps every
	// message well under NATS ack_wait and makes a millions-of-jobs board
	// resumable across slices and process restarts.
	CrawlSliceMaxPages   int `env:"CRAWL_SLICE_MAX_PAGES" envDefault:"50"`
	CrawlSliceMaxSeconds int `env:"CRAWL_SLICE_MAX_SECONDS" envDefault:"120"`

	// CrawlHostInterval spaces recipe-crawl requests to one host (listing,
	// detail and sitemap fetches), shared by every source in the process.
	// A recipe's pagination.delay_ms can only slow a host further.
	CrawlHostInterval time.Duration `env:"CRAWL_HOST_INTERVAL" envDefault:"1s"`

	// Destination enrichment (pkg/destination): read each live job listing's
	// final destination (the employer's page or ATS posting its board links
	// to) and prefer its description, deadline, location, salary and apply
	// URL. Runs inside the crawler on the product database
	// (PRODUCT_DATABASE_URL), with the crawler's user agent, the shared
	// per-host limiter and robots.txt. DESTINATION_ENRICH_INTERVAL=0 turns
	// it off.
	DestinationEnrichInterval time.Duration `env:"DESTINATION_ENRICH_INTERVAL" envDefault:"1m"`
	// DestinationEnrichBatch listings are claimed per tick, enriched
	// DestinationEnrichConcurrency at a time.
	DestinationEnrichBatch       int `env:"DESTINATION_ENRICH_BATCH" envDefault:"20"`
	DestinationEnrichConcurrency int `env:"DESTINATION_ENRICH_CONCURRENCY" envDefault:"4"`
	// DestinationBackfillPerTick bounds how many never-enriched listings
	// (new ones first, then the existing catalogue) join the queue per tick.
	DestinationBackfillPerTick int `env:"DESTINATION_BACKFILL_PER_TICK" envDefault:"20"`
	// DestinationRequeuePerTick bounds re-queues of listings whose boards
	// changed them since they were read.
	DestinationRequeuePerTick int `env:"DESTINATION_REQUEUE_PER_TICK" envDefault:"100"`
	// DestinationPerHostPerTick caps the listings of one board host enriched
	// per tick (each starts with a request on the board's host slot, which
	// the crawl shares); DestinationBacklogPause spaces ticks while a
	// backlog drains.
	DestinationPerHostPerTick int           `env:"DESTINATION_PER_HOST_PER_TICK" envDefault:"2"`
	DestinationBacklogPause   time.Duration `env:"DESTINATION_BACKLOG_PAUSE" envDefault:"10s"`
	// DestinationRecheck re-reads a merged destination (expiry, edits).
	DestinationRecheck time.Duration `env:"DESTINATION_RECHECK" envDefault:"72h"`
	// DestinationHTTPTimeoutSec bounds each hop (one request).
	DestinationHTTPTimeoutSec int `env:"DESTINATION_HTTP_TIMEOUT_SEC" envDefault:"15"`
	// DestinationMaxHops caps redirects (HTTP and meta refresh) per fetch;
	// DestinationMaxShorteners caps URL shorteners in one chain.
	DestinationMaxHops       int `env:"DESTINATION_MAX_HOPS" envDefault:"5"`
	DestinationMaxShorteners int `env:"DESTINATION_MAX_SHORTENERS" envDefault:"2"`
	// DestinationHostInterval is the minimum spacing between two requests to
	// one destination host (0: CRAWL_HOST_INTERVAL). robots.txt Crawl-delay
	// can only lengthen it.
	DestinationHostInterval time.Duration `env:"DESTINATION_HOST_INTERVAL" envDefault:"0s"`
	// DestinationLLMMaxPerTick caps LLM extractions per tick for pages with
	// no structured data and no readable main content (0 disables them).
	DestinationLLMMaxPerTick int `env:"DESTINATION_LLM_MAX_PER_TICK" envDefault:"2"`
	// DestinationRewriteApplyURL makes the clean destination URL the public
	// apply URL, so users land on the employer's page.
	DestinationRewriteApplyURL bool `env:"DESTINATION_REWRITE_APPLY_URL" envDefault:"true"`

	// CrawlRunLeaseTTLSec is the per-source run lease. Renewed every page so a
	// slow page never expires a live slice; a crashed owner's lease lapses
	// within one TTL and the watchdog reclaims the run. Keep ≥
	// CrawlSliceMaxSeconds so the watchdog never races an in-flight slice.
	CrawlRunLeaseTTLSec int `env:"CRAWL_RUN_LEASE_TTL_SEC" envDefault:"300"`

	// CrawlRunStuckMaxAttempts fails a run after this many slices without
	// completing — a backstop against a run that never converges (e.g. a
	// source that always errors mid-pagination) holding the single-flight slot.
	// Default 5: fail runs that never converge so single-flight does not
	// block a source forever. Set 0 only for emergency debugging.
	CrawlRunStuckMaxAttempts int `env:"CRAWL_RUN_STUCK_MAX_ATTEMPTS" envDefault:"5"`

	// CrawlRunWatchdogBatch caps how many lapsed runs the watchdog re-drives
	// per tick (each emit is backpressure-gated).
	CrawlRunWatchdogBatch int `env:"CRAWL_RUN_WATCHDOG_BATCH" envDefault:"50"`

	// There is no unblocker or proxy fallback: a site that blocks or
	// challenges the crawler is not crawled (no challenge bypasses).

	// Inference back-end (OpenAI-compatible). Used for recipe generation
	// and for peeling how_to_apply from opportunity descriptions after
	// crawl accept (paywall field). Empty disables both.
	// InferenceProvider: nvidia | google | custom. When set, fills default
	// BASE_URL/MODEL if those env vars are empty (see pkg/extraction).
	InferenceProvider string `env:"INFERENCE_PROVIDER" envDefault:""`
	InferenceBaseURL  string `env:"INFERENCE_BASE_URL" envDefault:""`
	InferenceAPIKey   string `env:"INFERENCE_API_KEY" envDefault:""`
	InferenceModel    string `env:"INFERENCE_MODEL" envDefault:""`
	// InferenceMaxOutputTokens caps max_tokens on chat requests.
	InferenceMaxOutputTokens int `env:"INFERENCE_MAX_OUTPUT_TOKENS" envDefault:"8192"`
	// InferenceContextTokens is the chat model's context length. When set,
	// max_tokens is lowered so prompt plus output fit, and prompts that
	// cannot fit fail fast instead of the model answering 400. 0 disables.
	InferenceContextTokens int `env:"INFERENCE_CONTEXT_TOKENS" envDefault:"0"`

	// Embeddings. When EMBEDDING_BASE_URL is empty, Extract.Embed() returns
	// an empty slice and the pipeline skips storing the vector — matching
	// degrades to skills+keyword scoring without the embedding term.
	// EmbeddingProvider: nvidia | google | custom (same as inference).
	// Prefer keeping NVIDIA/e5-1024 for product HNSW unless the column is changed.
	EmbeddingProvider string `env:"EMBEDDING_PROVIDER" envDefault:""`
	EmbeddingBaseURL  string `env:"EMBEDDING_BASE_URL" envDefault:""`
	EmbeddingAPIKey   string `env:"EMBEDDING_API_KEY" envDefault:""`
	EmbeddingModel    string `env:"EMBEDDING_MODEL" envDefault:""`
	// EmbeddingDimensions pins the embeddings API "dimensions" field for
	// Matryoshka models (Qwen3-Embedding); 0 omits it. Must equal EMBEDDING_DIM.
	EmbeddingDimensions int `env:"EMBEDDING_DIMENSIONS" envDefault:"0"`
	// EmbeddingInputType: "passage"/"query" for NVIDIA asymmetric E5; empty omits.
	EmbeddingInputType string `env:"EMBEDDING_INPUT_TYPE" envDefault:""`

	// Reranker — carried for consistency with the other apps. Crawler
	// doesn't currently rerank, but having the knobs in one config struct
	// keeps copy-paste safe.
	RerankBaseURL string `env:"RERANK_BASE_URL" envDefault:""`
	RerankAPIKey  string `env:"RERANK_API_KEY" envDefault:""`
	RerankModel   string `env:"RERANK_MODEL" envDefault:""`
	// RerankDialect: "tei" (default) or "openai"/"siliconflow" for /v1/rerank.
	RerankDialect string `env:"RERANK_DIALECT" envDefault:""`

	// Redirect service (for tracked /r/{slug} apply links).
	// RedirectServiceURI is the cluster-internal Connect RPC endpoint,
	// RedirectPublicBaseURL is the public origin /r/{slug} resolves at.
	// Leaving either blank keeps PublishHandler falling back to the raw
	// apply_url on every job.
	RedirectServiceURI    string `env:"REDIRECT_SERVICE_URI" envDefault:""`
	RedirectPublicBaseURL string `env:"REDIRECT_PUBLIC_BASE_URL" envDefault:""`

	// Trustage workflow loader — syncs definitions baked into the image
	// at /workflows into Trustage during the migration Job.
	// ProductDatabaseURL is the product (matching) database that holds the
	// opportunities table, used by POST /admin/how-to-apply/backfill. Use the
	// direct (non-pooler) DSN. Empty uses DATABASE_URL only when it holds
	// opportunities (single-database dev setups).
	ProductDatabaseURL string `env:"PRODUCT_DATABASE_URL" envDefault:""`

	TrustageURL          string `env:"TRUSTAGE_URL" envDefault:""`
	TrustageWorkflowsDir string `env:"TRUSTAGE_WORKFLOWS_DIR" envDefault:"/workflows"`
	// WorkflowNamespace replaces ${NAMESPACE} in the workflow definitions
	// (the namespace the opportunities apps run in). Empty falls back to
	// POD_NAMESPACE, then the pod's service-account namespace file.
	WorkflowNamespace string `env:"WORKFLOW_NAMESPACE" envDefault:""`
	// TrustageWorkflowAuth selects how workflow steps authenticate to the
	// opportunities admin endpoints: "service" (default; Trustage attaches
	// its own OAuth2 service token, nothing secret is stored in Trustage) or
	// "admin_token" (steps send X-Admin-Token with ADMIN_TOKEN, which
	// Trustage then stores in plain text). See pkg/trustagedefs.
	TrustageWorkflowAuth string `env:"TRUSTAGE_WORKFLOW_AUTH" envDefault:"service"`

	// CrawlBaseURL is the in-cluster URL Trustage uses to reach THIS crawler's
	// admin API for per-source crawl schedules (POST {base}/admin/sources/{id}/crawl).
	// Must be resolvable from the operations namespace where Trustage runs.
	// Empty derives http://opportunities-crawler.<namespace>.svc from the
	// workflow namespace.
	CrawlBaseURL string `env:"CRAWL_BASE_URL" envDefault:""`

	// PostgreSQL queue limits bound crawl production by actual processing
	// backlog. A slice finishes its current page, checkpoints it, then yields.
	IngestMaxPending   int64         `env:"INGEST_MAX_PENDING" envDefault:"100000"`
	IngestMaxOldestAge time.Duration `env:"INGEST_MAX_OLDEST_AGE" envDefault:"30m"`

	// SourceSchedulesEnabled gates the per-source Trustage schedule sync — the
	// event-driven crawl scheduling model. When true and a
	// TrustageURL is configured, source lifecycle mutations emit
	// sources.scheduling.changed.v1 and the crawler creates/archives a
	// per-source Trustage schedule to match the source's live status; a boot
	// reconcile + reconcile backstop heal drift. Defaults on.
	SourceSchedulesEnabled bool `env:"SOURCE_SCHEDULES_ENABLED" envDefault:"true"`

	// InternalOverdueInterval runs an in-process overdue crawl sweep so job
	// ingestion continues even when Trustage schedule reconcile or HTTP
	// callbacks fail (auth outages, missing workflows). Zero disables.
	// Default 15m matches definitions/trustage/source-crawl-overdue.json.
	InternalOverdueInterval time.Duration `env:"INTERNAL_OVERDUE_INTERVAL" envDefault:"15m"`

	// RetentionInterval runs the crawl-plane retention sweep in-process
	// (queue, ingest events, crawl jobs/runs, frontier, catalog commands —
	// windows in repository.DefaultRetentionPolicy). In-process because
	// these tables are never cleaned otherwise: the TimescaleDB jobs never
	// ran on Neon. Zero disables.
	RetentionInterval time.Duration `env:"RETENTION_INTERVAL" envDefault:"1h"`

	// AdminToken is a shared secret accepted via X-Admin-Token (or Bearer)
	// for machine callers such as Trustage crons. Empty = JWT-only.
	AdminToken string `env:"ADMIN_TOKEN" envDefault:""`
	// AdminServiceCallers lists the service_name claims of internal platform
	// services allowed to call the admin routes with their own service token
	// (Trustage steps with auth mode "service"). The token must also carry
	// this app's OAUTH2_RESOURCE_AUDIENCE. Trustage's tenancy service
	// account is named "service_trustage", which the token hook emits as
	// service_name. Empty allows no service callers.
	AdminServiceCallers string `env:"ADMIN_SERVICE_CALLERS" envDefault:"service_trustage"`

	// Recipe generation knobs. RECIPE_ENABLED defaults on so active
	// extraction recipes (structured, deterministic) are preferred over
	// connectors when present. Generation still requires an LLM for
	// synthesising new recipes; execution does not.
	RecipeEnabled         bool    `env:"RECIPE_ENABLED"            envDefault:"true"`
	RecipeSampleCount     int     `env:"RECIPE_SAMPLE_COUNT"       envDefault:"4"` // reserved for Plan 5 backfill sampling
	RecipePassThreshold   float64 `env:"RECIPE_PASS_THRESHOLD"     envDefault:"0.8"`
	RecipeMaxGenAttempts  int     `env:"RECIPE_MAX_GEN_ATTEMPTS"   envDefault:"3"`
	RecipeRegenRejectRate float64 `env:"RECIPE_REGEN_REJECT_RATE"  envDefault:"0.5"`
	RecipeRegenMinPages   int     `env:"RECIPE_REGEN_MIN_PAGES"    envDefault:"20"`

	// Analytics (OpenObserve) — shared across every opportunities service.
	AnalyticsBaseURL  string `env:"ANALYTICS_BASE_URL" envDefault:""`
	AnalyticsOrg      string `env:"ANALYTICS_ORG" envDefault:"default"`
	AnalyticsUsername string `env:"ANALYTICS_USERNAME" envDefault:""`
	AnalyticsPassword string `env:"ANALYTICS_PASSWORD" envDefault:""`

	// ContentOrigin is the public CDN origin used when building cache-purge URLs.
	ContentOrigin string `env:"CONTENT_ORIGIN" envDefault:"https://opportunities-data.stawi.org"`

	// CloudflareZoneID / CloudflareAPIToken: when both set, the publish handler
	// best-effort purges opportunities-data.stawi.org edge cache after each
	// upload. When either is empty, the purger is a silent no-op (useful for
	// local dev).
	CloudflareZoneID   string `env:"CLOUDFLARE_ZONE_ID" envDefault:""`
	CloudflareAPIToken string `env:"CLOUDFLARE_API_TOKEN" envDefault:""`

	// OpportunityKindsDir is the directory holding the opportunity-kinds YAML
	// registry. Mounted as a ConfigMap in production at this path.
	OpportunityKindsDir string `env:"OPPORTUNITY_KINDS_DIR" envDefault:"/etc/opportunity-kinds"`
}

// leaseSliceMarginSec is the slack the run lease keeps over a slice: a slice
// can overrun its budget by the fetch in flight when the deadline passes,
// and that fetch may first wait out the host's Crawl-delay (up to
// robots.MaxCrawlDelay).
const leaseSliceMarginSec = 60 + int(robots.MaxCrawlDelay/time.Second)

// EffectiveRunLeaseTTLSec is CrawlRunLeaseTTLSec, raised to at least
// CrawlSliceMaxSeconds plus a margin: a shorter lease lets the watchdog take
// a run away from a live pod mid-slice. clamped reports the raise.
func (c CrawlerConfig) EffectiveRunLeaseTTLSec() (sec int, clamped bool) {
	slice := c.CrawlSliceMaxSeconds
	if slice <= 0 {
		slice = 120
	}
	if floor := slice + leaseSliceMarginSec; c.CrawlRunLeaseTTLSec < floor {
		return floor, true
	}
	return c.CrawlRunLeaseTTLSec, false
}
