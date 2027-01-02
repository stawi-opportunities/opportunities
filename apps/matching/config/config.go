package config

import (
	"strings"
	"time"

	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// CandidatesConfig embeds Frame's ConfigurationDefault and adds
// candidate-service-specific settings.
type CandidatesConfig struct {
	fconfig.ConfigurationDefault

	// Age retention (LISTING_RETENTION_*): the setup Job's one-time
	// backfill expires the listings the rule expires (catalogfix.
	// ExpireStaleListings). Keep it equal to the worker's.
	jobqueue.RetentionConfig

	// Cloudflare R2 — one account token authorised on all three
	// product-opportunities buckets. Matching uses the archive
	// bucket only for raw CV bytes uploaded by candidates.
	R2AccountID       string `env:"R2_ACCOUNT_ID"        envDefault:""`
	R2AccessKeyID     string `env:"R2_ACCESS_KEY_ID"     envDefault:""`
	R2SecretAccessKey string `env:"R2_SECRET_ACCESS_KEY" envDefault:""`
	R2Endpoint        string `env:"R2_ENDPOINT"          envDefault:""`
	R2ArchiveBucket   string `env:"R2_ARCHIVE_BUCKET"    envDefault:"product-opportunities-archive"`
	// R2AttachmentsBucket is the applications app's attachments bucket: the
	// account delete removes a seeker's attachment files from it. Unset: a
	// delete is refused while the seeker has attachment files.
	R2AttachmentsBucket string `env:"R2_ATTACHMENTS_BUCKET" envDefault:""`

	// AI inference back-end (OpenAI-compatible).
	// InferenceProvider: nvidia | google | custom (see pkg/extraction).
	InferenceProvider string `env:"INFERENCE_PROVIDER" envDefault:""`
	InferenceBaseURL  string `env:"INFERENCE_BASE_URL" envDefault:""`
	InferenceAPIKey   string `env:"INFERENCE_API_KEY"  envDefault:""`
	InferenceModel    string `env:"INFERENCE_MODEL"    envDefault:""`
	// InferenceMaxOutputTokens caps max_tokens on chat requests.
	InferenceMaxOutputTokens int `env:"INFERENCE_MAX_OUTPUT_TOKENS" envDefault:"8192"`
	// InferenceContextTokens is the chat model's context length. When set,
	// max_tokens is lowered so prompt plus output fit, and prompts that
	// cannot fit fail fast instead of the model answering 400. 0 disables.
	InferenceContextTokens int `env:"INFERENCE_CONTEXT_TOKENS" envDefault:"0"`
	// InferenceMaxConcurrency caps simultaneous chat calls from this process
	// (INFERENCE_MAX_CONCURRENCY). Callers beyond it wait for a slot instead
	// of queueing on the GPU. 0 disables.
	InferenceMaxConcurrency int `env:"INFERENCE_MAX_CONCURRENCY" envDefault:"4"`
	// InferencePriority is the vLLM scheduling priority of chat calls made
	// on behalf of a user (INFERENCE_PRIORITY; lower runs first). Matching's
	// own enrichment calls are sent at extraction.PriorityBackground.
	InferencePriority int `env:"INFERENCE_PRIORITY" envDefault:"0"`
	// InferencePriorityEnabled (INFERENCE_PRIORITY_ENABLED) sends
	// InferencePriority to vLLM. Turn it on only once vLLM runs
	// --scheduling-policy=priority.
	InferencePriorityEnabled bool `env:"INFERENCE_PRIORITY_ENABLED" envDefault:"false"`
	// InferenceTimeoutSec is the chat client's timeout. CV sectioning
	// generates thousands of tokens; Frame's 30 s default cut it off.
	InferenceTimeoutSec int `env:"INFERENCE_TIMEOUT_SEC" envDefault:"180"`
	// EmbeddingTimeoutSec is the embedding and rerank client's timeout.
	EmbeddingTimeoutSec int `env:"EMBEDDING_TIMEOUT_SEC" envDefault:"30"`

	// CVUploadRateLimit caps CV uploads per candidate within
	// CVUploadRateWindow (each one queues an LLM sectioning job). 0 disables.
	CVUploadRateLimit  int           `env:"CV_UPLOAD_RATE_LIMIT"  envDefault:"5"`
	CVUploadRateWindow time.Duration `env:"CV_UPLOAD_RATE_WINDOW" envDefault:"10m"`
	// CVUploadAttemptLimit caps upload attempts per candidate within the
	// same window, counted before parsing (unreadable and hostile files
	// included). 0 disables it.
	CVUploadAttemptLimit int `env:"CV_UPLOAD_ATTEMPT_LIMIT" envDefault:"20"`

	// Embeddings — optional, graceful no-op when empty.
	// EmbeddingProvider: nvidia | google | custom.
	EmbeddingProvider string `env:"EMBEDDING_PROVIDER" envDefault:""`
	EmbeddingBaseURL  string `env:"EMBEDDING_BASE_URL" envDefault:""`
	EmbeddingAPIKey   string `env:"EMBEDDING_API_KEY"  envDefault:""`
	EmbeddingModel    string `env:"EMBEDDING_MODEL"    envDefault:""`
	// EmbeddingDimensions pins the embeddings "dimensions" field (Matryoshka
	// MRL). Multilingual llama-nemotron is native 2048 — pin 1024 to match
	// opportunities.embedding / candidate_match_indexes vector(1024).
	// 0 omits the field (native width).
	EmbeddingDimensions int `env:"EMBEDDING_DIMENSIONS" envDefault:"1024"`
	// EmbeddingInputType: "passage"/"query" for NVIDIA asymmetric E5; empty omits.
	EmbeddingInputType string `env:"EMBEDDING_INPUT_TYPE" envDefault:""`

	// Reranker (cross-encoder, e.g. BAAI/bge-reranker-v2-m3 via TEI).
	// Matcher falls back to retrieval-order when unset.
	RerankBaseURL string `env:"RERANK_BASE_URL" envDefault:""`
	RerankAPIKey  string `env:"RERANK_API_KEY"  envDefault:""`
	RerankModel   string `env:"RERANK_MODEL"    envDefault:""`
	// RerankDialect: "tei" (default) or "openai"/"siliconflow" for /v1/rerank.
	RerankDialect string `env:"RERANK_DIALECT" envDefault:""`

	// Matching-stage feature flags.
	RerankEnabled     bool    `env:"RERANK_ENABLED"      envDefault:"false"`
	RerankSampleRatio float64 `env:"RERANK_SAMPLE_RATIO" envDefault:"1.0"`
	RerankTopK        int     `env:"RERANK_TOP_K"        envDefault:"100"`

	// OpportunityKindsDir is the directory holding the opportunity-kinds YAML
	// registry. Mounted as a ConfigMap in production at this path.
	OpportunityKindsDir string `env:"OPPORTUNITY_KINDS_DIR" envDefault:"/etc/opportunity-kinds"`

	// CV-pipeline queue subject URLs. The cv-extract / cv-improve /
	// cv-embed handlers are durable Frame Queue subscribers (per the
	// async decision tree: external LLM calls + long-running work →
	// Queue, not Events). Each maps to its own NATS subject under
	// the svc_opportunities_matching stream so per-stage backpressure
	// + dead-letter behaviour is independent. Empty defaults to the
	// in-memory driver so local dev / tests work without NATS.
	//
	// Frame rejects push:// as a *publisher* scheme (push is subscriber-
	// only). When CV_*_QUEUE_URL is push://..., set the matching
	// CV_*_PUBLISH_URL to gcppubsub://project/topic (or leave empty and
	// the binary derives gcppubsub from GCP_PROJECT + push host).
	CVExtractQueueURL   string `env:"CV_EXTRACT_QUEUE_URL"   envDefault:"mem://svc.opportunities.matching.cv.extract.v1"`
	CVImproveQueueURL   string `env:"CV_IMPROVE_QUEUE_URL"   envDefault:"mem://svc.opportunities.matching.cv.improve.v1"`
	CVEmbedQueueURL     string `env:"CV_EMBED_QUEUE_URL"     envDefault:"mem://svc.opportunities.matching.cv.embed.v1"`
	CVExtractPublishURL string `env:"CV_EXTRACT_PUBLISH_URL" envDefault:""`
	CVImprovePublishURL string `env:"CV_IMPROVE_PUBLISH_URL" envDefault:""`
	CVEmbedPublishURL   string `env:"CV_EMBED_PUBLISH_URL"   envDefault:""`
	// GCPProject is used to derive gcppubsub:// publish URLs from push://
	// subscriber URLs when CV_*_PUBLISH_URL is unset.
	GCPProject string `env:"GCP_PROJECT" envDefault:""`

	// Candidate-embedding queue: cv-embed publishes CandidateEmbeddingV1 here;
	// the candidate-change consumer drains it for gap-fill + rerank. Dedicated
	// durable queue (not the shared events bus) so the flow is isolated + robust.
	CandidateEmbeddingQueueURI  string `env:"CANDIDATE_EMBEDDING_QUEUE_URI"  envDefault:"mem://candidate_embedding"`
	CandidateEmbeddingQueueName string `env:"CANDIDATE_EMBEDDING_QUEUE_NAME" envDefault:"candidate_embedding"`

	// Opportunity fan-out (Path A): worker publishes OpportunityFanOutV1 after
	// embed; this consumer runs FanOut so matches collect as jobs arrive.
	// Production sets OPPORTUNITY_FANOUT_QUEUE_URI to the NATS workqueue DSN.
	// Default mem:// is for local/dev only.
	OpportunityFanOutQueueURI  string `env:"OPPORTUNITY_FANOUT_QUEUE_URI"  envDefault:"mem://svc.opportunities.matching.opportunity.fanout.v1"`
	OpportunityFanOutQueueName string `env:"OPPORTUNITY_FANOUT_QUEUE_NAME" envDefault:"svc.opportunities.matching.opportunity.fanout.v1"`

	// Application stage stream: Stawi Hire publishes seeker-visible stage
	// changes on SubjectApplicationStageChanged; this consumer records them in
	// the outcome ledger without a tracker read. Production sets
	// APPLICATION_STAGE_QUEUE_URI to the same NATS URL as the ATS publisher's
	// APPLICATION_STAGE_QUEUE_URL. Default mem:// is for local/dev only.
	ApplicationStageQueueURI  string `env:"APPLICATION_STAGE_QUEUE_URI"  envDefault:"mem://svc.opportunities.ats.application.stage_changed.v1"`
	ApplicationStageQueueName string `env:"APPLICATION_STAGE_QUEUE_NAME" envDefault:"svc.opportunities.ats.application.stage_changed.v1"`
	// MatchingFanOutEnabled defaults OFF (product: invoke-only matching).
	// Set true to re-enable live Path A fan-out as jobs arrive.
	MatchingFanOutEnabled bool `env:"MATCHING_FANOUT_ENABLED" envDefault:"false"`
	// POST /_admin/matches/refanout re-publishes fan-out for live listings
	// after a matching rule change. Batch caps one call; rate bounds publishes
	// per second so the consumer is not flooded.
	MatchingRefanOutMaxBatch   int     `env:"MATCHING_REFANOUT_MAX_BATCH"    envDefault:"500"`
	MatchingRefanOutRatePerSec float64 `env:"MATCHING_REFANOUT_RATE_PER_SEC" envDefault:"50"`
	// Retire pass (refanout?retire=true): listings evaluated per call and the
	// safety breaker on matches retired per call.
	MatchingRetireMaxBatch   int `env:"MATCHING_RETIRE_MAX_BATCH"    envDefault:"50"`
	MatchingRetireMaxPerCall int `env:"MATCHING_RETIRE_MAX_PER_CALL" envDefault:"1000"`
	// MatchingRetireMaxCallSeconds is the in-process time budget of one retire call.
	MatchingRetireMaxCallSeconds int `env:"MATCHING_RETIRE_MAX_CALL_SECONDS" envDefault:"20"`
	// MatchingRefanOutPublishURI is the queue URI re-fan-out publishes to
	// (default: OPPORTUNITY_FANOUT_QUEUE_URI). Set it when that is a pull
	// subscription URI that cannot be used for publishing.
	MatchingRefanOutPublishURI string `env:"MATCHING_REFANOUT_PUBLISH_URI" envDefault:""`

	// PlansURL is embedded into the weekly-jobs-digest event so the
	// notification service's email template doesn't have to assume the
	// host. Empty derives <PUBLIC_SITE_URL>/pricing/.
	PlansURL string `env:"PLANS_URL" envDefault:""`

	// Digest schedule (who receives summaries on each Trustage fire).
	// Trustage cron_expr in definitions/trustage/*-digest.json is the
	// wall-clock schedule (edit those JSON schedules to change when the
	// job runs). These env vars control recipient filtering:
	//   DIGEST_DEFAULT_CADENCE = auto|daily|weekly
	//   DIGEST_WEEKLY_WEEKDAY  = monday…sunday (or 0–6, Sunday=0)
	//   DIGEST_TIMEZONE        = IANA zone for weekday evaluation
	DigestDefaultCadence string `env:"DIGEST_DEFAULT_CADENCE" envDefault:"auto"`
	DigestWeeklyWeekday  string `env:"DIGEST_WEEKLY_WEEKDAY"  envDefault:"monday"`
	DigestTimezone       string `env:"DIGEST_TIMEZONE"        envDefault:"UTC"`

	// Twice-daily digest local-hour windows (inclusive start, exclusive end
	// semantics are applied by the digest scheduler in a later task).
	DigestTwiceDailyMorningStart int `env:"DIGEST_TWICE_DAILY_MORNING_START" envDefault:"8"`
	DigestTwiceDailyMorningEnd   int `env:"DIGEST_TWICE_DAILY_MORNING_END" envDefault:"10"`
	DigestTwiceDailyEveningStart int `env:"DIGEST_TWICE_DAILY_EVENING_START" envDefault:"17"`
	DigestTwiceDailyEveningEnd   int `env:"DIGEST_TWICE_DAILY_EVENING_END" envDefault:"19"`

	// ValkeyURL is the Valkey/Redis connection URL for the distributed debouncer.
	// When empty (default) the in-memory MemoryDebouncer is used, which is safe
	// for dev/test but does not survive restarts or span multiple replicas.
	ValkeyURL string `env:"VALKEY_URL" envDefault:""`

	// MatchingCandidateChangeEnabled: consumer still runs for index updates;
	// product default is index-only gap-fill (skip of GapFill is a later task).
	// Set MATCHING_CANDIDATE_CHANGE_ENABLED=false to disable in emergency.
	MatchingCandidateChangeEnabled bool `env:"MATCHING_CANDIDATE_CHANGE_ENABLED" envDefault:"true"`
	// Candidate re-embed sweep: rebuilds seeker vectors from before the Qwen
	// query instruction (candidate_match_indexes.embedding_version < 2),
	// CANDIDATE_REEMBED_BATCH per Trustage pass (CANDIDATE_REEMBED_INTERVAL is
	// the legacy loop interval; the Trustage schedule controls cadence). Off
	// by default: turn it on once every matching pod runs this release
	// (docs/ops/matching-pipeline.md).
	CandidateReembedEnabled  bool          `env:"CANDIDATE_REEMBED_ENABLED" envDefault:"false"`
	CandidateReembedBatch    int           `env:"CANDIDATE_REEMBED_BATCH" envDefault:"32"`
	CandidateReembedInterval time.Duration `env:"CANDIDATE_REEMBED_INTERVAL" envDefault:"30s"`
	// MatchingMinScore is the default cosine-combined score floor for new
	// candidate_match_indexes rows (0–1). Default 0.70 quality floor.
	// Only opportunities scoring at or above this threshold become matches.
	// Per-candidate rules can raise it.
	MatchingMinScore float64 `env:"MATCHING_MIN_SCORE" envDefault:"0.70"`
	// MatchingAlertMinScore is the fit a match must reach to be named in a
	// match alert or digest (0–1; out of range: matching.DefaultAlertMinScore,
	// whose comment gives the calibration behind 0.85). It applies only to
	// alerts: the shortlist floor stays MATCHING_MIN_SCORE.
	MatchingAlertMinScore float64 `env:"MATCHING_ALERT_MIN_SCORE" envDefault:"0.85"`
	// ActiveJobLimitMax is the server cap on the candidate's
	// active_job_limit preference (default 1, minimum 1). Values above the
	// cap are refused by the preferences API; lowering it never removes
	// existing active jobs.
	ActiveJobLimitMax int `env:"ACTIVE_JOB_LIMIT_MAX" envDefault:"5"`
	// WeeklyJobsDigestEnabled turns on the free seekers' weekly "new jobs"
	// email. Off: free seekers get no automatic matching or digests, only
	// the single delayed match teaser (owner decision 2026-12-09).
	WeeklyJobsDigestEnabled bool `env:"WEEKLY_JOBS_DIGEST_ENABLED" envDefault:"false"`

	// CatalogQualityBackfillEnabled runs, in the setup Job, the audited
	// repair of catalog rows stored before ingest cleaned them (future
	// posted_at, employment-type spellings, a remote flag on on-site
	// occupations, country codes that are no country): see catalogquality.
	// A repaired row no longer matches, so later runs change nothing.
	CatalogQualityBackfillEnabled bool `env:"CATALOG_QUALITY_BACKFILL_ENABLED" envDefault:"true"`
	// Semantic-first reverse-KNN knobs (MatchInvoke / GapFill).
	// MATCHING_SEMANTIC_RECALL: HNSW neighbour count (default 250).
	// MATCHING_SEMANTIC_MAX_DISTANCE: cosine distance ceiling 0–2 (default 0.90).
	//   Set to a negative value to disable the SQL distance cap.
	// MATCHING_HARD_GEO: when true, country is a SQL filter (legacy). Default
	//   false — geo stays soft so retrieval maximises semantic recall.
	MatchingSemanticRecall      int     `env:"MATCHING_SEMANTIC_RECALL"       envDefault:"250"`
	MatchingSemanticMaxDistance float64 `env:"MATCHING_SEMANTIC_MAX_DISTANCE" envDefault:"0.90"`
	MatchingHardGeo             bool    `env:"MATCHING_HARD_GEO"              envDefault:"false"`
	// Per-plan daily UTC invoke (MatchInvoke) limits. Enforced when invoke
	// matching lands; defaults mirror free / starter / managed entitlements.
	MatchingInvokeLimitFree    int  `env:"MATCHING_INVOKE_LIMIT_FREE" envDefault:"1"`
	MatchingInvokeLimitStarter int  `env:"MATCHING_INVOKE_LIMIT_STARTER" envDefault:"30"`
	MatchingInvokeLimitManaged int  `env:"MATCHING_INVOKE_LIMIT_MANAGED" envDefault:"100"`
	MatchingRerankerEnabled    bool `env:"MATCHING_RERANKER_ENABLED"         envDefault:"false"`
	MatchingDLQThreshold       int  `env:"MATCHING_DLQ_THRESHOLD"            envDefault:"5"`
	// MatchingDeadletterQueueURL is the publisher for messages the DLQ guard
	// drops after MATCHING_DLQ_THRESHOLD attempts. With NATS, include the
	// stream_* parameters so the stream is created at startup.
	MatchingDeadletterQueueURL string `env:"MATCHING_DEADLETTER_QUEUE_URL" envDefault:"mem://svc.opportunities.matching.deadletter"`
	MatchingDebounceTTLSeconds int    `env:"MATCHING_DEBOUNCE_TTL_SECONDS"     envDefault:"60"`
	// PooledReranker bounds: a cloud cross-encoder over RERANK_TOP_K docs
	// takes seconds, so the per-call timeout must be generous (the old
	// hardcoded 1s timed out → reranker silently fell back to bi-encoder).
	MatchingRerankerTimeoutSeconds int `env:"MATCHING_RERANKER_TIMEOUT_SECONDS" envDefault:"30"`
	MatchingRerankerConcurrency    int `env:"MATCHING_RERANKER_CONCURRENCY"     envDefault:"8"`
	// Phase-4 extension-facing /api/me/* routes (rules, matches poll).
	MatchingExtensionEnabled bool `env:"MATCHING_EXTENSION_ENABLED" envDefault:"true"`

	// AuthRequireJWT requires a configured OIDC JWT authenticator at boot.
	// Default true: private routes never fall open to X-Candidate-ID.
	// Set AUTH_REQUIRE_JWT=false only for local/tests without OIDC (header
	// fallback via NewCandidateAuth(nil)). Never disable in production.
	// Public endpoints (healthz, plan catalog, webhooks) are registered
	// without auth middleware — that is the only "open" surface.
	AuthRequireJWT bool `env:"AUTH_REQUIRE_JWT" envDefault:"true"`

	// AdminSharedSecret authenticates Trustage / machine callers of
	// /_admin/* via X-Admin-Token (or Authorization: Bearer). Required
	// in production alongside or instead of admin-role JWTs.
	AdminSharedSecret string `env:"ADMIN_SHARED_SECRET" envDefault:""`
	// AdminServiceCallers lists the service_name claims of internal platform
	// services allowed to call the admin routes with their own service token
	// (Trustage steps with auth mode "service"). The token must also carry
	// this app's OAUTH2_RESOURCE_AUDIENCE. Trustage's tenancy service
	// account is named "service_trustage", which the token hook emits as
	// service_name. Empty allows no service callers.
	AdminServiceCallers string `env:"ADMIN_SERVICE_CALLERS" envDefault:"service_trustage"`
	// TalentServiceCallers lists the service_name claims allowed to list
	// consented talent (GET /_internal/talent*): the Stawi CV Hire ATS.
	// The token must carry the internal role and this app's audience.
	TalentServiceCallers string `env:"TALENT_SERVICE_CALLERS" envDefault:"service_ats"`
	// PostReviewModeratorContactIDs are the profile-service contact ids of
	// the moderators told when a post is held for review (comma-separated),
	// read when the review notices are sent (pkg/postreview). Deprecated:
	// the Stawi CV partition's alert contacts (admin Users & settings, the
	// stawi_cv wizard) win; this list is used only while there are none,
	// for one release. They should
	// be email contacts (a phone contact is sent an SMS, never WhatsApp).
	// Empty tells no one: each hold waits, its notice pending, and the
	// moderation_review_notices_oldest_pending_age_seconds gauge grows.
	PostReviewModeratorContactIDs []string `env:"POST_REVIEW_MODERATOR_CONTACT_IDS" envSeparator:"," envDefault:""`

	// Portfolio ("My work") photos live in PortfolioBucket — a dedicated
	// private R2 bucket, never the CV archive — when it and the R2
	// credentials are set, else in the platform files service, and are
	// served only through signed URLs. Bucket lifecycle: private, no public
	// access, no expiry rule (objects are deleted explicitly when a seeker or
	// moderator removes a photo), abort incomplete multipart uploads.
	// PortfolioURLSigningKey is the dedicated secret (>= 32 bytes) that
	// signs photo URLs. Unset: the portfolio routes are off (the seeker tab
	// stays hidden; Hire shows "not available yet"). Rotating it only
	// invalidates outstanding photo URLs, which last 15 minutes anyway.
	// PortfolioPhotoBaseURL is the public origin + gateway prefix the photo
	// route is reachable at.
	PortfolioBucket        string `env:"PORTFOLIO_BUCKET"          envDefault:""`
	PortfolioURLSigningKey string `env:"PORTFOLIO_URL_SIGNING_KEY" envDefault:""`
	PortfolioPhotoBaseURL  string `env:"PORTFOLIO_PHOTO_BASE_URL"  envDefault:"https://api.stawi.org/matching"`

	// Billing / payments. BillingServiceURI points at the co-deployed
	// service-payment + service-billing pod (set live to
	// http://service-payment.finance.svc:80). When empty the billing
	// routes serve the plan catalog + degrade checkout to a 503 (NopGateway)
	// so the binary still boots without a payment backend in dev/test.
	BillingServiceURI string `env:"BILLING_SERVICE_URI" envDefault:""`
	// FileServiceURI is the antinvestor files Connect endpoint. When set,
	// CV uploads are stored via the platform files service; when empty,
	// matching falls back to the product R2 archive bucket.
	FileServiceURI string `env:"FILE_SERVICE_URI" envDefault:""`
	// ProfileServiceURI is service-profile (platform person + contacts).
	// When set, CV-discovered emails/phones are Ensure'd onto the profile
	// (canonical contact store for checkout, notify, login). Empty skips sync.
	ProfileServiceURI string `env:"PROFILE_SERVICE_URI" envDefault:""`
	// ATSServiceURI is the Stawi CV Hire ATS (opportunities-ats). The account
	// delete withdraws and anonymises the seeker's applications to employers
	// there, and the export lists them, with the seeker's own token (no
	// service credentials). Unset: account delete is refused.
	ATSServiceURI string `env:"ATS_SERVICE_URI" envDefault:""`
	// MailboxServiceURI is the shared Mailbox Service (antinvestor/service-mailbox).
	// When set, candidates can connect a mailbox (IMAP/SMTP app password or
	// configured OAuth provider) and Stawi CV consumes its normalized event
	// stream to surface application updates. Empty disables the connected
	// email settings/worker gracefully.
	MailboxServiceURI string `env:"MAILBOX_SERVICE_URI" envDefault:""`
	// MailboxOAuthProviders lists OAuth providers enabled on the deployment
	// (comma-separated: gmail,microsoft). The Mailbox Service itself owns the
	// OAuth client secrets; this only controls which connect buttons Stawi CV
	// offers after an operator enables them.
	MailboxOAuthProviders string `env:"MAILBOX_OAUTH_PROVIDERS" envDefault:""`
	// EmailInsightEnabled turns on the background mailbox-event consumer. It
	// still requires MAILBOX_SERVICE_URI and AI inference; with either absent
	// the worker stays off while local signals/API remain available.
	EmailInsightEnabled       bool          `env:"EMAIL_INSIGHT_ENABLED" envDefault:"true"`
	EmailInsightInterval      time.Duration `env:"EMAIL_INSIGHT_INTERVAL" envDefault:"2m"`
	EmailInsightLease         time.Duration `env:"EMAIL_INSIGHT_LEASE" envDefault:"5m"`
	EmailInsightBatch         int           `env:"EMAIL_INSIGHT_BATCH" envDefault:"10"`
	EmailInsightEventsLimit   int           `env:"EMAIL_INSIGHT_EVENT_LIMIT" envDefault:"100"`
	EmailInsightMaxPages      int           `env:"EMAIL_INSIGHT_MAX_PAGES" envDefault:"5"`
	EmailInsightMinConfidence float64       `env:"EMAIL_INSIGHT_MIN_CONFIDENCE" envDefault:"0.45"`
	EmailInsightAutoApply     float64       `env:"EMAIL_INSIGHT_AUTO_APPLY_THRESHOLD" envDefault:"0.90"`
	EmailInsightBackfillDays  int           `env:"EMAIL_INSIGHT_BACKFILL_DAYS" envDefault:"90"`

	// Candidate tracker reminder delivery outbox (service-notification). The
	// worker is disabled gracefully when NOTIFICATION_SERVICE_URI is unset;
	// queued rows stay pending and no loop errors.
	ReminderDeliveryEnabled     bool          `env:"REMINDER_DELIVERY_ENABLED" envDefault:"true"`
	ReminderDeliveryInterval    time.Duration `env:"REMINDER_DELIVERY_INTERVAL" envDefault:"1m"`
	ReminderDeliveryLease       time.Duration `env:"REMINDER_DELIVERY_LEASE" envDefault:"2m"`
	ReminderDeliveryBatch       int           `env:"REMINDER_DELIVERY_BATCH" envDefault:"50"`
	ReminderDeliveryMaxAttempts int           `env:"REMINDER_DELIVERY_MAX_ATTEMPTS" envDefault:"8"`
	ReminderDeliveryRetryBase   time.Duration `env:"REMINDER_DELIVERY_RETRY_BASE" envDefault:"1m"`
	ReminderDeliveryRetryCap    time.Duration `env:"REMINDER_DELIVERY_RETRY_CAP" envDefault:"1h"`
	ReminderDeliveryRetention   time.Duration `env:"REMINDER_DELIVERY_RETENTION" envDefault:"720h"`
	// ReminderQuietStartHour / ReminderQuietEndHour are local-time quiet hours
	// for reminders (default 20:00-08:00). Reminders due inside the window are
	// deferred to its end; job-closed status updates are transactional and skip it.
	ReminderQuietStartHour int    `env:"REMINDER_QUIET_START_HOUR" envDefault:"20"`
	ReminderQuietEndHour   int    `env:"REMINDER_QUIET_END_HOUR" envDefault:"8"`
	ReminderQuietTimezone  string `env:"REMINDER_QUIET_TIMEZONE" envDefault:"UTC"`

	// JobClosureSweep scans tracked active applications whose linked
	// opportunity closed/expired/was withdrawn, emitting one timeline event,
	// stopping reminders and enqueueing one closure notification.
	JobClosureSweepEnabled  bool          `env:"JOB_CLOSURE_SWEEP_ENABLED" envDefault:"true"`
	JobClosureSweepInterval time.Duration `env:"JOB_CLOSURE_SWEEP_INTERVAL" envDefault:"5m"`
	JobClosureSweepBatch    int           `env:"JOB_CLOSURE_SWEEP_BATCH" envDefault:"100"`

	// NotificationServiceURI is service-notification. Candidate-facing
	// messages use NotificationService.Send (same client setup as profile).
	NotificationServiceURI string `env:"NOTIFICATION_SERVICE_URI" envDefault:""`
	// NotificationServiceWorkloadAPITargetPath is the SPIFFE workload API
	// target for service-notification (profile/fintech use the same pattern).
	NotificationServiceWorkloadAPITargetPath string `env:"NOTIFICATION_SERVICE_WORKLOAD_API_TARGET_PATH" envDefault:"/ns/notifications/sa/service-notification"`
	// NotificationSenderTenantID / NotificationSenderPartitionID name the
	// Stawi CV product partition that candidate mail is sent under and its
	// templates are kept in: its support_contacts.email (hello@stawicv.com)
	// is the From address. Unset sends under this service account's own
	// partition (the platform's sender).
	NotificationSenderTenantID    string `env:"NOTIFICATION_SENDER_TENANT_ID" envDefault:""`
	NotificationSenderPartitionID string `env:"NOTIFICATION_SENDER_PARTITION_ID" envDefault:""`
	// Message templates registered in service-notification (profile-style
	// MESSAGE_TEMPLATE_* config; override without code changes).
	MessageTemplateMatchesReady  string `env:"MESSAGE_TEMPLATE_MATCHES_READY" envDefault:"template.opportunities.matches.ready"`
	MessageTemplateMatchesFree   string `env:"MESSAGE_TEMPLATE_MATCHES_FREE" envDefault:"template.opportunities.matches.free"`
	MessageTemplateMatchesDigest string `env:"MESSAGE_TEMPLATE_MATCHES_DIGEST" envDefault:"template.opportunities.matches.digest"`
	// WhatsAppTemplateFreeTeaser is the Meta template the free teaser is sent
	// as on WhatsApp. Leave it empty until Meta approves stawi_free_match
	// (docs/ops/whatsapp-owner-checklist.md 8.5): empty keeps the approved
	// stawi_job_matches.
	WhatsAppTemplateFreeTeaser string `env:"WHATSAPP_TEMPLATE_FREE_TEASER" envDefault:""`
	// WhatsAppTemplate* name the Meta template each notification is sent as
	// on WhatsApp. Leave each empty until Meta approves it
	// (docs/ops/whatsapp-owner-checklist.md 8.6 onwards), then set it and
	// re-run the matching setup Job. While empty, the notification goes out
	// on WhatsApp as free-form text and service-notification falls back to
	// the seeker's email address when Meta refuses it.
	WhatsAppTemplateRenewalDue        string `env:"WHATSAPP_TEMPLATE_RENEWAL_DUE" envDefault:""`
	WhatsAppTemplatePassEnding        string `env:"WHATSAPP_TEMPLATE_PASS_ENDING" envDefault:""`
	WhatsAppTemplatePassEnded         string `env:"WHATSAPP_TEMPLATE_PASS_ENDED" envDefault:""`
	WhatsAppTemplateATSReport         string `env:"WHATSAPP_TEMPLATE_ATS_REPORT" envDefault:""`
	WhatsAppTemplateCVUpdate          string `env:"WHATSAPP_TEMPLATE_CV_UPDATE" envDefault:""`
	WhatsAppTemplateInterviewInvite   string `env:"WHATSAPP_TEMPLATE_INTERVIEW_INVITE" envDefault:""`
	WhatsAppTemplateInterviewBooked   string `env:"WHATSAPP_TEMPLATE_INTERVIEW_BOOKED" envDefault:""`
	WhatsAppTemplateApplicationUpdate string `env:"WHATSAPP_TEMPLATE_APPLICATION_UPDATE" envDefault:""`
	WhatsAppTemplatePostLive          string `env:"WHATSAPP_TEMPLATE_POST_LIVE" envDefault:""`
	WhatsAppTemplatePostNotApproved   string `env:"WHATSAPP_TEMPLATE_POST_NOT_APPROVED" envDefault:""`
	// WhatsAppTemplateNewJobs applies only while WEEKLY_JOBS_DIGEST_ENABLED.
	WhatsAppTemplateNewJobs string `env:"WHATSAPP_TEMPLATE_NEW_JOBS" envDefault:""`
	// MessageTemplateRenewalDue is a monthly subscription's "renewal due,
	// pay now" notice (the pass reminders' sibling with the pay link).
	MessageTemplateRenewalDue string `env:"MESSAGE_TEMPLATE_RENEWAL_DUE" envDefault:"template.opportunities.renewal.due"`
	// NotifyWhatsAppLive / NotifySMSLive say whether service-notification can
	// deliver on WhatsApp (a live tx route) and SMS (a provider). A channel
	// that is not live is never chosen: alerts go to the seeker's email, and
	// Settings shows the toggle as coming soon. Set NOTIFY_WHATSAPP_LIVE from
	// the same switch that turns the WhatsApp routes on.
	NotifyWhatsAppLive              bool   `env:"NOTIFY_WHATSAPP_LIVE" envDefault:"false"`
	NotifySMSLive                   bool   `env:"NOTIFY_SMS_LIVE" envDefault:"false"`
	MessageTemplateWeeklyJobsDigest string `env:"MESSAGE_TEMPLATE_WEEKLY_JOBS_DIGEST" envDefault:"template.opportunities.weekly_jobs.digest"`
	MessageTemplateCVStaleNudge     string `env:"MESSAGE_TEMPLATE_CV_STALE_NUDGE" envDefault:"template.opportunities.cv.stale_nudge"`
	// MessageTemplateATSReport is the paid $2 CV ATS report email (HTML attachment).
	MessageTemplateATSReport string `env:"MESSAGE_TEMPLATE_ATS_REPORT" envDefault:"template.opportunities.cv.ats_report"`
	// MessageTemplateATSInterviewScheduled is created by this setup Job for
	// the ATS app, which sends it; keep it equal to the ATS app's value.
	MessageTemplateATSInterviewScheduled string `env:"MESSAGE_TEMPLATE_ATS_INTERVIEW_SCHEDULED" envDefault:"template.opportunities.ats.interview.scheduled"`
	// MessageTemplatePassEndingSoon / MessageTemplatePassEnded are the
	// one-month pass reminder (3 days before) and expiry emails.
	MessageTemplatePassEndingSoon string `env:"MESSAGE_TEMPLATE_PASS_ENDING_SOON" envDefault:"template.opportunities.pass.ending_soon"`
	MessageTemplatePassEnded      string `env:"MESSAGE_TEMPLATE_PASS_ENDED" envDefault:"template.opportunities.pass.ended"`
	// MessageTemplateATSApplicationUpdated is created by this setup Job for
	// the ATS app's application-status mail (received, rejected, hired).
	MessageTemplateATSApplicationUpdated string `env:"MESSAGE_TEMPLATE_ATS_APPLICATION_UPDATED" envDefault:"template.opportunities.ats.application.updated"`
	// MessageTemplateATSWorkspaceInvite is created by this setup Job for the
	// ATS app's workspace invitation.
	MessageTemplateATSWorkspaceInvite string `env:"MESSAGE_TEMPLATE_ATS_WORKSPACE_INVITE" envDefault:"template.opportunities.ats.workspace.invite"`
	// MessageTemplateATSInterviewProposed is created by this setup Job for
	// the ATS app's "pick an interview time" email.
	MessageTemplateATSInterviewProposed string `env:"MESSAGE_TEMPLATE_ATS_INTERVIEW_PROPOSED" envDefault:"template.opportunities.ats.interview.proposed"`
	// MessageTemplateATSApplicantNew is created by this setup Job for the
	// ATS app's "new applicant" message to a free post's poster.
	MessageTemplateATSApplicantNew string `env:"MESSAGE_TEMPLATE_ATS_APPLICANT_NEW" envDefault:"template.opportunities.ats.applicant.new"`
	// Candidate tracker reminder/closure templates (owned by Stawi CV).
	MessageTemplateReminderDue       string `env:"MESSAGE_TEMPLATE_REMINDER_DUE" envDefault:"template.opportunities.reminder.due"`
	MessageTemplateInterviewReminder string `env:"MESSAGE_TEMPLATE_INTERVIEW_REMINDER" envDefault:"template.opportunities.interview.reminder"`
	MessageTemplateInterviewInvite   string `env:"MESSAGE_TEMPLATE_INTERVIEW_INVITE" envDefault:"template.opportunities.interview.invite"`
	MessageTemplateJobClosed         string `env:"MESSAGE_TEMPLATE_JOB_CLOSED" envDefault:"template.opportunities.job.closed"`
	MessageTemplateDeadlineReminder  string `env:"MESSAGE_TEMPLATE_DEADLINE_REMINDER" envDefault:"template.opportunities.deadline.reminder"`
	MessageTemplateHearBackPrompt    string `env:"MESSAGE_TEMPLATE_HEAR_BACK_PROMPT" envDefault:"template.opportunities.application.hear_back"`
	// MessageTemplatePostIntakeLink / _Help / _Pay and
	// MessageTemplatePostExpiring are created by this setup Job for the ATS
	// app's job posting messages (the WhatsApp/SMS post intake replies and
	// the paid posting messages); keep them equal to the ATS app's values.
	MessageTemplatePostIntakeLink string `env:"MESSAGE_TEMPLATE_POST_INTAKE_LINK" envDefault:"template.opportunities.post.intake.link"`
	MessageTemplatePostIntakeHelp string `env:"MESSAGE_TEMPLATE_POST_INTAKE_HELP" envDefault:"template.opportunities.post.intake.help"`
	MessageTemplatePostIntakePay  string `env:"MESSAGE_TEMPLATE_POST_INTAKE_PAY" envDefault:"template.opportunities.post.intake.pay"`
	MessageTemplatePostExpiring   string `env:"MESSAGE_TEMPLATE_POST_EXPIRING" envDefault:"template.opportunities.post.expiring"`
	// BillingWebhookSecret is the HMAC-SHA256 key of the payment completion
	// webhook: X-Payment-Signature = sha256=hex(HMAC(secret,
	// "<X-Payment-Timestamp>.<raw body>")), timestamp within 5 minutes.
	// Empty leaves the webhook route unregistered.
	BillingWebhookSecret string `env:"BILLING_WEBHOOK_SECRET" envDefault:""`
	// BillingReconcileBatch bounds how many pending checkouts one
	// POST /_admin/billing/reconcile sweep examines.
	BillingReconcileBatch int `env:"BILLING_RECONCILE_BATCH" envDefault:"200"`
	// BillingRefundEventGrace is how long a full refund of a subscription
	// payment, seen by the checkout refund watch, waits for billing's
	// subscription.refunded event before the reconciler applies it itself
	// (two of billing's daily refund checks plus a margin).
	BillingRefundEventGrace time.Duration `env:"BILLING_REFUND_EVENT_GRACE" envDefault:"52h"`
	// BillingSubscriptionsURI is service-billing (BillingService +
	// CollectionService). When set, seeker plans are sold as monthly
	// subscriptions kept in billing: checkout calls StartSubscription, the
	// setup Job publishes the seeker plans as a billing catalog version, the
	// reconciler reads subscriptions (GetSubscription) and refunds, and
	// cancel stops the renewal. Empty keeps one-month pass checkout.
	BillingSubscriptionsURI string `env:"BILLING_SUBSCRIPTIONS_URI" envDefault:""`
	// BillingPlanProducts names the payment provider product that charges a
	// monthly plan in a currency: "starter:USD=dodo/pdt_1,managed:USD=dodo/pdt_2".
	// The setup Job publishes them with the plans; a USD plan without one
	// cannot be paid by card. The ids differ per environment (test / live).
	BillingPlanProducts string `env:"BILLING_PLAN_PRODUCTS" envDefault:""`
	// BillingTenantID / BillingPartitionID name the Stawi CV partition the
	// billing subscriptions, invoices and their checkout sessions live in
	// (sent as X-Tenant-Id / X-Partition-Id). Empty falls back to
	// NOTIFICATION_SENDER_TENANT_ID / NOTIFICATION_SENDER_PARTITION_ID (the
	// same product partition). Required with BILLING_SUBSCRIPTIONS_URI.
	BillingTenantID    string `env:"BILLING_TENANT_ID" envDefault:""`
	BillingPartitionID string `env:"BILLING_PARTITION_ID" envDefault:""`
	// BillingLifecycleQueueURI is the Frame queue service-billing publishes
	// SubscriptionLifecycleEvents to for this product (an integration route
	// or its default BILLING_SUBSCRIPTION_LIFECYCLE_TOPIC_URI). Empty
	// disables the consumer; the reconciler still mirrors subscriptions.
	BillingLifecycleQueueURI  string `env:"BILLING_LIFECYCLE_QUEUE_URI" envDefault:""`
	BillingLifecycleQueueName string `env:"BILLING_LIFECYCLE_QUEUE_NAME" envDefault:"billing.subscription.lifecycle"`
	// PublicSiteURL is the public site origin, the one place this service
	// takes it from: checkout return and cancel URLs
	// (…/dashboard/?billing=success), e-mail links and the pricing link.
	PublicSiteURL string `env:"PUBLIC_SITE_URL" envDefault:"https://stawicv.com"`
	// CheckoutServiceURI is the base for checkout's internal session API
	// (cluster DNS, e.g. http://service-payment-checkout.finance.svc:80).
	// When set, CreateCheckout opens the pay.stawi.org hosted checkout page;
	// without it checkout is refused.
	CheckoutServiceURI string `env:"CHECKOUT_SERVICE_URI" envDefault:""`
	// CheckoutInternalToken authenticates POST /internal/v1/sessions on checkout.
	// Must match CHECKOUT_INTERNAL_TOKEN or CHECKOUT_SIGNING_SECRET there.
	CheckoutInternalToken string `env:"CHECKOUT_INTERNAL_TOKEN" envDefault:""`
	// CheckoutPublicBaseURL is the public pay page origin and optional path prefix
	// (e.g. https://stawicv.com/pay), sent to checkout as public_base_url.
	CheckoutPublicBaseURL string `env:"CHECKOUT_PUBLIC_BASE_URL" envDefault:"https://pay.stawi.org"`
	// MobileMoneyCapabilityURL is the mobile money rail's live collection
	// capability, the in-cluster GET /capability the hosted checkout reads
	// (e.g. http://service-payment-pawapay.prod-payments.svc/capability).
	// A seeker's checkout is priced in the local currency only when their
	// profile has a phone mobile money collects from there; otherwise in
	// USD, paid by card. Empty: mobile money counts as unavailable, so
	// every locality priced for mobile money only is charged in USD.
	MobileMoneyCapabilityURL string `env:"MOBILE_MONEY_CAPABILITY_URL" envDefault:""`

	// ChatAgentServiceURI is the platform chat-agent Connect base
	// (e.g. https://api.stawi.org/chat-agent). Required for /me/chat.
	ChatAgentServiceURI string `env:"CHAT_AGENT_SERVICE_URI" envDefault:""`
	// ChatAgentEnabled must be true with a non-empty URI. There is no local
	// MeChatHandler fallback — misconfig returns 503 on /me/chat.
	ChatAgentEnabled bool `env:"CHAT_AGENT_ENABLED" envDefault:"false"`

	// --- WhatsApp assistant (pkg/whatsappbot; docs/superpowers/specs/
	// 2026-12-03-whatsapp-assistant-design.md). Off until the Stawi CV
	// WhatsApp number is set up in service-notification.

	// WhatsAppAssistantEnabled turns the conversation on: a subscriber on
	// the WhatsApp rx route's queue (WhatsAppAssistantQueueURL).
	WhatsAppAssistantEnabled bool `env:"WHATSAPP_ASSISTANT_ENABLED" envDefault:"false"`
	// WhatsAppAssistantQueueURL is the rx route's queue service-notification
	// publishes inbound WhatsApp messages to.
	WhatsAppAssistantQueueURL string `env:"WHATSAPP_ASSISTANT_QUEUE_URL" envDefault:""`
	// WhatsAppAssistantPartitionID, when set, is the Stawi CV partition;
	// messages tagged with another partition are dropped.
	WhatsAppAssistantPartitionID string `env:"WHATSAPP_ASSISTANT_PARTITION_ID" envDefault:""`
	// WhatsAppAssistantSearchAPIURL is the api service the assistant's job
	// search calls (GET /api/search), in-cluster.
	WhatsAppAssistantSearchAPIURL string `env:"WHATSAPP_ASSISTANT_SEARCH_API_URL" envDefault:""`
	// WhatsAppAssistantPostsEnabled offers "Post a job"; set it from the
	// same value as ATS POSTS_ENABLED (and ATS post intake on).
	WhatsAppAssistantPostsEnabled bool `env:"WHATSAPP_ASSISTANT_POSTS_ENABLED" envDefault:"false"`
	// WhatsAppAssistantPostIntakeURL is the ATS post intake queue
	// (ATS POSTS_INTAKE_QUEUE_URL) the assistant publishes drafts to.
	WhatsAppAssistantPostIntakeURL string `env:"WHATSAPP_ASSISTANT_POST_INTAKE_URL" envDefault:""`
	// WhatsAppAssistantSessionTTL ends an idle conversation.
	WhatsAppAssistantSessionTTL time.Duration `env:"WHATSAPP_ASSISTANT_SESSION_TTL" envDefault:"30m"`
	// WhatsAppAssistantWindowLimit / Window / DailyLimit rate-limit each
	// sender.
	WhatsAppAssistantWindowLimit int           `env:"WHATSAPP_ASSISTANT_WINDOW_LIMIT" envDefault:"20"`
	WhatsAppAssistantWindow      time.Duration `env:"WHATSAPP_ASSISTANT_WINDOW" envDefault:"10m"`
	WhatsAppAssistantDailyLimit  int           `env:"WHATSAPP_ASSISTANT_DAILY_LIMIT" envDefault:"150"`
}

// BillingPartition is the partition billing subscriptions live in:
// BILLING_TENANT_ID / BILLING_PARTITION_ID, else the notification sender
// partition (the Stawi CV product partition).
func (c *CandidatesConfig) BillingPartition() (tenantID, partitionID string) {
	tenantID, partitionID = strings.TrimSpace(c.BillingTenantID), strings.TrimSpace(c.BillingPartitionID)
	if tenantID == "" && partitionID == "" {
		return strings.TrimSpace(c.NotificationSenderTenantID), strings.TrimSpace(c.NotificationSenderPartitionID)
	}
	return tenantID, partitionID
}
