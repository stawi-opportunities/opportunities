package service

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/destination"
)

// DestinationEnrichDeps wires destination enrichment into the crawler.
type DestinationEnrichDeps struct {
	// DB is the product database (opportunities, opportunity_destinations).
	DB destination.DBFunc
	// UserAgent is the crawler's identity (USER_AGENT).
	UserAgent string
	// HostLimiter is the crawler's process-wide per-host limiter.
	HostLimiter *httpx.HostLimiter
	// LLM is the bounded last-resort extractor; nil disables it.
	LLM destination.LLMExtractor
	// LLMContext tags LLM calls with their scheduling priority.
	LLMContext func(context.Context) context.Context

	HopTimeout    time.Duration
	MaxHops       int
	MaxShorteners int
	HostInterval  time.Duration
	LLMMaxPerTick int
	Policy        destination.Policy
	Runner        destination.RunnerConfig
	// OptOuts is the owner-managed opt-out list (nil checks nothing).
	OptOuts crawlpolicy.OptOuts
}

// NewDestinationRunner builds the enrichment loop. Every hop is a request of
// a public-address-only client that never follows redirects itself, so the
// fetcher applies the crawl policy (the opt-out list, robots.txt Crawl-delay,
// 429 cooldown) on the shared host limiter and detects traps (challenges,
// captchas, logins) at each hop. robots.txt is read by the public client,
// which follows its redirects.
func NewDestinationRunner(deps DestinationEnrichDeps) (*destination.Runner, *destination.Store) {
	client := httpx.NewPublicNoRedirectClient(deps.HopTimeout)
	fetcher := destination.NewFetcher(client, deps.HostLimiter, destination.FetchConfig{
		UserAgent: deps.UserAgent, MaxHops: deps.MaxHops, MaxShorteners: deps.MaxShorteners, HostInterval: deps.HostInterval,
		RobotsDoer: httpx.NewPublicClient(deps.HopTimeout), OptOuts: deps.OptOuts,
	})
	enricher := destination.NewEnricher(fetcher, deps.LLM, deps.LLMContext, destination.EnricherConfig{LLMMaxPerTick: deps.LLMMaxPerTick})
	store := destination.NewStore(deps.DB, deps.Policy)
	return destination.NewRunner(store, enricher, deps.Runner), store
}

// DestinationStatsHandler reports the enrichment queue by status, with the
// listings whose description the destination improved, and the domains
// that refuse us most.
//
//	GET /admin/destination/stats → 200 {statuses: [{status, count, improved}], blocked_domains: [...]}
func DestinationStatsHandler(store *destination.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if store == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "destination enrichment disabled"})
			return
		}
		stats, err := store.Stats(r.Context())
		if err != nil {
			http.Error(w, `{"error":"stats failed"}`, http.StatusInternalServerError)
			return
		}
		blocked, err := store.BlockedDomains(r.Context(), 25)
		if err != nil {
			http.Error(w, `{"error":"stats failed"}`, http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"statuses": stats, "blocked_domains": blocked})
	}
}
