// Package config defines the PostgreSQL ingestion worker configuration.
package config

import (
	"time"

	fconfig "github.com/pitabwire/frame/v3/config"
)

type Config struct {
	fconfig.ConfigurationDefault

	// ProductDatabaseURL is the Neon (or other) product SoT for opportunities
	// catalog writes. When set, queue claim/ack stay on DATABASE_URL (crawl)
	// and Complete/SetEmbedding/ReconcileSource use this URL. Empty keeps
	// legacy single-database mode.
	ProductDatabaseURL string `env:"PRODUCT_DATABASE_URL" envDefault:""`

	PostgresBatchSize    int           `env:"POSTGRES_BATCH_SIZE" envDefault:"100"`
	PostgresConcurrency  int           `env:"POSTGRES_CONCURRENCY" envDefault:"8"`
	PostgresPollInterval time.Duration `env:"POSTGRES_POLL_INTERVAL" envDefault:"1s"`
	PostgresLease        time.Duration `env:"POSTGRES_LEASE" envDefault:"2m"`
	PostgresMaxAttempts  int           `env:"POSTGRES_MAX_ATTEMPTS" envDefault:"10"`

	// HowToApplyUnpeeledMode is what a listing's public description shows
	// until the how-to-apply backfill has peeled it (HOW_TO_APPLY_UNPEELED_MODE):
	// "hold" (default) publishes a placeholder and keeps the raw text private,
	// "excerpt" publishes the opening (can leak instructions near the top),
	// "publish" publishes the raw text, paywalled instructions included.
	// Rollout: run publish until the backlog drains, then hold; deploy the
	// crawler before the worker (docs/ops/crawl-pipeline.md).
	HowToApplyUnpeeledMode string `env:"HOW_TO_APPLY_UNPEELED_MODE" envDefault:"hold"`

	// Source reconciliation (reconcile_source catalog commands): after a
	// complete crawl pass, deactivate listings the crawl did not observe.
	// ReconcileMode: dry_run (default: log and record the would-deactivate
	// counts, change nothing) | enforce | off.
	ReconcileMode string `env:"RECONCILE_MODE" envDefault:"dry_run"`
	// ReconcileGrace: a listing must be unseen since the crawl start minus
	// this before it is deactivated (one missed crawl never hides it).
	ReconcileGrace time.Duration `env:"RECONCILE_GRACE" envDefault:"48h"`
	// Blast-radius breaker: a reconcile that would hide more than this share
	// of a source's active listings, or more than this many, is parked
	// (catalog_commands status dead, alerted) instead of applied.
	ReconcileMaxFraction float64 `env:"RECONCILE_MAX_FRACTION" envDefault:"0.3"`
	ReconcileMaxRows     int     `env:"RECONCILE_MAX_ROWS" envDefault:"500"`
	// ReconcileMinRows is the breaker's floor: the fraction only parks a
	// reconcile that would hide at least this many listings.
	ReconcileMinRows int `env:"RECONCILE_MIN_ROWS" envDefault:"5"`
	// ReconcileMissedPasses: a listing is deactivated only after this many
	// consecutive complete passes of its source missed it.
	ReconcileMissedPasses int `env:"RECONCILE_MISSED_PASSES" envDefault:"2"`

	// Embeddings — optional. Dimensions must match opportunities.embedding
	// vector(1024). Live path: Complete → Frame Queue (WorkerEmbedQueueURL)
	// → EmbedHandler → SetEmbedding.
	// EmbeddingProvider: nvidia | google | custom (see pkg/extraction).
	EmbeddingProvider   string `env:"EMBEDDING_PROVIDER" envDefault:""`
	EmbeddingBaseURL    string `env:"EMBEDDING_BASE_URL" envDefault:""`
	EmbeddingAPIKey     string `env:"EMBEDDING_API_KEY" envDefault:""`
	EmbeddingModel      string `env:"EMBEDDING_MODEL" envDefault:""`
	EmbeddingDimensions int    `env:"EMBEDDING_DIMENSIONS" envDefault:"1024"`
	// EmbeddingInputType is required by NVIDIA asymmetric E5 NIMs
	// ("passage" for opportunity documents, "query" for search). Empty
	// omits the field for TEI/OpenAI-compat hosts that reject it.
	EmbeddingInputType string `env:"EMBEDDING_INPUT_TYPE" envDefault:""`
	// EmbeddingMaxConcurrency caps simultaneous embedding calls from this
	// process (EMBEDDING_MAX_CONCURRENCY). The embedder shares the GPU with
	// the chat model, so a backlog drain must not saturate it. 0 disables.
	EmbeddingMaxConcurrency int `env:"EMBEDDING_MAX_CONCURRENCY" envDefault:"4"`
	// WorkerEmbedQueueURL publishes SubjectWorkerEmbed jobs. Prefer:
	//   gcppubsub://stawi-opportunities/opportunities-worker-embed
	WorkerEmbedQueueURL string `env:"WORKER_EMBED_QUEUE_URL" envDefault:""`
	// WorkerEmbedSubscribeURL consumes embed jobs. Prefer pull subscription:
	//   gcppubsub://stawi-opportunities/opportunities-worker-embed-pull
	// Empty → reuse WorkerEmbedQueueURL (mem://).
	WorkerEmbedSubscribeURL string `env:"WORKER_EMBED_SUBSCRIBE_URL" envDefault:""`
	// MatchingFanOutQueueURL publishes SubjectOpportunityFanOut. Prefer:
	//   gcppubsub://stawi-opportunities/opportunities-fanout
	MatchingFanOutQueueURL string `env:"MATCHING_FANOUT_QUEUE_URL" envDefault:""`
	// EmployerListingQueueURL consumes SubjectEmployerListing: Stawi CV Hire
	// (ATS) job listing changes, applied to the catalog. The ATS publishes
	// to the same JetStream stream. Empty leaves employer jobs off the board.
	EmployerListingQueueURL string `env:"EMPLOYER_LISTING_QUEUE_URL" envDefault:""`
}

func Load() (Config, error) { return fconfig.FromEnv[Config]() }
