// Package config loads apps/frontier-worker runtime configuration.
package config

import (
	"time"

	fconfig "github.com/pitabwire/frame/v3/config"
)

// Config for apps/frontier-worker. Frame base handles Postgres +
// pub/sub + OTEL. The worker dequeues URLs from url_frontier, fetches each,
// extracts schema.org JobPosting JSON-LD, and enqueues accepted rows.
type Config struct {
	fconfig.ConfigurationDefault

	// OpportunityKindsDir is the on-disk fallback when R2-backed
	// definitions aren't configured. Mirrors apps/crawler.
	OpportunityKindsDir string `env:"OPPORTUNITY_KINDS_DIR" envDefault:"/etc/opportunity-kinds"`

	// UserAgent for outbound HTTP. Mirrors crawler.
	UserAgent string `env:"USER_AGENT" envDefault:"opportunities-bot/2.0 (+https://stawicv.com)"`
	// RespectRobots makes every outbound crawl fetch obey the host's
	// robots.txt for UserAgent. Off only for tests against local fixtures.
	RespectRobots bool `env:"CRAWL_RESPECT_ROBOTS" envDefault:"true"`

	// HTTPTimeoutSec bounds the per-URL fetch. Default 20s.
	HTTPTimeoutSec int `env:"HTTP_TIMEOUT_SEC" envDefault:"20"`

	// Unblocker fallback — same contract as the crawler.
	UnblockerProxyURL   string `env:"UNBLOCKER_PROXY_URL"`
	UnblockerCACert     string `env:"UNBLOCKER_CA_CERT"`
	UnblockerTimeoutSec int    `env:"UNBLOCKER_TIMEOUT_SEC" envDefault:"60"`

	ScrapeDoToken   string `env:"SCRAPEDO_TOKEN"`
	ScrapeDoRender  bool   `env:"SCRAPEDO_RENDER" envDefault:"false"`
	ScrapeDoSuper   bool   `env:"SCRAPEDO_SUPER" envDefault:"false"`
	ScrapeDoGeoCode string `env:"SCRAPEDO_GEOCODE"`

	DequeueBatch       int           `env:"DEQUEUE_BATCH" envDefault:"5"`
	MaxAttempts        int           `env:"MAX_ATTEMPTS" envDefault:"5"`
	IdleTickSeconds    int           `env:"IDLE_TICK_SECONDS" envDefault:"5"`
	IngestMaxPending   int64         `env:"INGEST_MAX_PENDING" envDefault:"100000"`
	IngestMaxOldestAge time.Duration `env:"INGEST_MAX_OLDEST_AGE" envDefault:"30m"`

	// Inference back-end for peeling how_to_apply after accept. Empty
	// disables peel (listings keep a combined description until backfill).
	// InferenceProvider: nvidia | google | custom (see pkg/extraction).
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
	InferenceTimeoutSec    int `env:"INFERENCE_TIMEOUT_SEC" envDefault:"120"`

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
	InferenceMaxConcurrency int `env:"INFERENCE_MAX_CONCURRENCY" envDefault:"2"`
	// InferencePriority is the vLLM scheduling priority of this process's
	// chat calls (INFERENCE_PRIORITY; lower runs first). Crawling is
	// background work, so user-facing matching calls overtake it.
	InferencePriority int `env:"INFERENCE_PRIORITY" envDefault:"10"`
	// InferencePriorityEnabled (INFERENCE_PRIORITY_ENABLED) sends
	// InferencePriority to vLLM. Turn it on only once vLLM runs
	// --scheduling-policy=priority.
	InferencePriorityEnabled bool `env:"INFERENCE_PRIORITY_ENABLED" envDefault:"false"`
}

// Load parses env into Config using Frame's env loader.
func Load() (Config, error) {
	return fconfig.FromEnv[Config]()
}
