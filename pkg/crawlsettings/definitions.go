// Package crawlsettings is the runtime store for the crawl plane's
// operational knobs: the values an operator tunes from the admin UI instead
// of editing deployment env vars.
//
// Every knob is declared once here (Def): its key, type, bounds, default and
// the env var that sets it today. Resolution order, in the process that
// consumes a knob, is: an admin override in the crawl_settings table, else
// the env var, else the default. Overrides are validated against the Def on
// write (Service.Set) and again on read (Provider), so a bad row can never
// reach a consumer.
//
// Deliberately absent: anything whose change could weaken a safety boundary
// or that holds a secret (robots.txt handling, the SSRF guard, the host
// blocklist, credentials, database and queue URLs). Those stay deploy-only;
// docs/ops/crawl-settings.md lists them and why.
package crawlsettings

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Type is a setting's value type.
type Type string

const (
	TypeEnum     Type = "enum"
	TypeInt      Type = "int"
	TypeFloat    Type = "float"
	TypeDuration Type = "duration"
	TypeBool     Type = "bool"
)

// Apply says when a changed value takes effect in its consumers.
type Apply string

const (
	// ApplyLive: consumers re-read the value on every use; a change is
	// picked up within the provider's refresh interval (30s by default).
	ApplyLive Apply = "live"
	// ApplyRestart: the value sizes something built at start-up (a worker
	// pool, a semaphore); it is read when the process next starts.
	ApplyRestart Apply = "restart"
)

// Def declares one setting.
type Def struct {
	Key         string   `json:"key"`
	Group       string   `json:"group"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Type        Type     `json:"type"`
	Default     string   `json:"default"`
	Env         string   `json:"env"`
	Enum        []string `json:"enum,omitempty"`
	// Min and Max bound int, float and duration values (inclusive). For a
	// duration they are Go duration strings.
	Min string `json:"min,omitempty"`
	Max string `json:"max,omitempty"`
	// Consumers are the processes that read the setting.
	Consumers []string `json:"consumers"`
	Apply     Apply    `json:"apply"`
	// Confirm marks a switch whose change can hide or expose listings in
	// bulk: the API refuses it without an explicit confirmation.
	Confirm bool `json:"confirm"`
	// ConfirmWhen requires a confirmation for values that loosen a safety
	// rule beyond its default: ConfirmBelowDefault, ConfirmAboveDefault or
	// ConfirmZero (shown to the operator as a hint).
	ConfirmWhen string `json:"confirm_when,omitempty"`
	// AllowZero accepts 0 below Min (0 disables the rule).
	AllowZero bool `json:"allow_zero,omitempty"`
}

// ConfirmWhen values.
const (
	ConfirmBelowDefault = "below the default"
	ConfirmAboveDefault = "above the default"
	ConfirmZero         = "0 (no limit)"
)

// Setting keys.
const (
	KeyHowToApplyUnpeeledMode        = "how_to_apply.unpeeled_mode"
	KeyHowToApplyBackfillLimit       = "how_to_apply.backfill_limit"
	KeyHowToApplyBackfillConcurrency = "how_to_apply.backfill_concurrency"
	KeyHowToApplyBackfillInterval    = "how_to_apply.backfill_interval"

	KeyReconcileMode         = "reconcile.mode"
	KeyReconcileGrace        = "reconcile.grace"
	KeyReconcileMaxFraction  = "reconcile.max_fraction"
	KeyReconcileMaxRows      = "reconcile.max_rows"
	KeyReconcileMinRows      = "reconcile.min_rows"
	KeyReconcileMissedPasses = "reconcile.missed_passes"

	KeyExpiryMode        = "expiry.mode"
	KeyExpiryInterval    = "expiry.interval"
	KeyExpiryMinAge      = "expiry.min_age"
	KeyExpiryMissedRuns  = "expiry.missed_runs"
	KeyExpiryMaxAge      = "expiry.max_age"
	KeyExpiryMaxFraction = "expiry.max_fraction"
	KeyExpiryMaxRows     = "expiry.max_rows"
	KeyExpiryMinRows     = "expiry.min_rows"
	KeyExpiryMaxTotal    = "expiry.max_total"
	KeyExpiryClosedGrace = "expiry.closed_grace"

	KeyCrawlSliceMaxPages      = "crawl.slice_max_pages"
	KeyCrawlWorldwideShare     = "crawl.worldwide_share"
	KeyCrawlOverdueBatch       = "crawl.overdue_batch"
	KeyCrawlRunWatchdogBatch   = "crawl.run_watchdog_batch"
	KeyCrawlHostInterval       = "crawl.host_interval"
	KeyCrawlSliceMaxSeconds    = "crawl.slice_max_seconds"
	KeyCrawlRunStuckAttempts   = "crawl.run_stuck_max_attempts"
	KeyIngestMaxPending        = "crawl.ingest_max_pending"
	KeyIngestMaxOldestAge      = "crawl.ingest_max_oldest_age"
	KeyRecipeBackfillLimit     = "recipe.backfill_limit"
	KeyRecipeRegenRejectRate   = "recipe.regen_reject_rate"
	KeyRecipeRegenMinPages     = "recipe.regen_min_pages"
	KeyRecipePassThreshold     = "recipe.pass_threshold"
	KeyRecipeSampleCount       = "recipe.sample_count"
	KeyInferenceMaxConcurrency = "inference.max_concurrency"

	KeyFrontierDequeueBatch = "frontier.dequeue_batch"
	KeyFrontierMaxAttempts  = "frontier.max_attempts"
	KeyFrontierIdleTick     = "frontier.idle_tick_seconds"

	KeyWorkerBatchSize      = "worker.batch_size"
	KeyWorkerConcurrency    = "worker.concurrency"
	KeyWorkerMaxAttempts    = "worker.max_attempts"
	KeyEmbeddingConcurrency = "worker.embedding_max_concurrency"
)

const (
	consumerCrawler  = "crawler"
	consumerWorker   = "worker"
	consumerFrontier = "frontier-worker"
)

var modes = []string{"enforce", "dry_run", "off"}

// defs is the registry, in display order.
var defs = []Def{
	// How-to-apply peel.
	{Key: KeyHowToApplyUnpeeledMode, Group: "how_to_apply", Label: "Unpeeled listing text",
		Description: "What a listing's public description shows until the how-to-apply backfill has peeled it. hold: a placeholder (raw text stays private); excerpt: the opening (can leak instructions near the top); publish: the raw text, paywalled instructions included.",
		Type:        TypeEnum, Enum: []string{"hold", "excerpt", "publish"}, Default: "hold", Env: "HOW_TO_APPLY_UNPEELED_MODE",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, Confirm: true},
	{Key: KeyHowToApplyBackfillLimit, Group: "how_to_apply", Label: "Backfill rows per tick",
		Description: "Listings the how-to-apply backfill peels per tick.",
		Type:        TypeInt, Default: "25", Min: "1", Max: "200", Env: "HOW_TO_APPLY_BACKFILL_LIMIT",
		Consumers: []string{consumerCrawler}, Apply: ApplyLive},
	{Key: KeyHowToApplyBackfillConcurrency, Group: "how_to_apply", Label: "Backfill concurrency",
		Description: "Listings a backfill tick peels at once (each is one inference call).",
		Type:        TypeInt, Default: "2", Min: "1", Max: "16", Env: "HOW_TO_APPLY_BACKFILL_CONCURRENCY",
		Consumers: []string{consumerCrawler}, Apply: ApplyLive},
	{Key: KeyHowToApplyBackfillInterval, Group: "how_to_apply", Label: "Backfill interval",
		Description: "Pause between in-process backfill ticks. 0 stops the in-process loop (the Trustage schedule still runs).",
		Type:        TypeDuration, Default: "1m", Min: "0s", Max: "24h", Env: "HOW_TO_APPLY_BACKFILL_INTERVAL",
		Consumers: []string{consumerCrawler}, Apply: ApplyLive},

	// Source reconciliation.
	{Key: KeyReconcileMode, Group: "reconcile", Label: "Reconcile mode",
		Description: "After a complete crawl pass, deactivate listings the crawl did not observe. enforce: deactivate (within the breaker); dry_run: record what would be deactivated, change nothing; off: skip.",
		Type:        TypeEnum, Enum: modes, Default: "enforce", Env: "RECONCILE_MODE",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, Confirm: true},
	{Key: KeyReconcileGrace, Group: "reconcile", Label: "Grace period",
		Description: "A listing must be unseen since the crawl start minus this before it is deactivated.",
		Type:        TypeDuration, Default: "48h", Min: "12h", Max: "720h", Env: "RECONCILE_GRACE",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmBelowDefault},
	{Key: KeyReconcileMaxFraction, Group: "reconcile", Label: "Breaker: max share",
		Description: "A reconcile that would hide more than this share of a source's active listings is parked (with at least the minimum rows).",
		Type:        TypeFloat, Default: "0.3", Min: "0.01", Max: "0.5", Env: "RECONCILE_MAX_FRACTION",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},
	{Key: KeyReconcileMaxRows, Group: "reconcile", Label: "Breaker: max rows",
		Description: "A reconcile that would hide more than this many listings is parked.",
		Type:        TypeInt, Default: "500", Min: "1", Max: "100000", Env: "RECONCILE_MAX_ROWS",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},
	{Key: KeyReconcileMinRows, Group: "reconcile", Label: "Breaker: min rows",
		Description: "The share rule only parks a reconcile that would hide at least this many listings. At most 50, and at most the max rows.",
		Type:        TypeInt, Default: "5", Min: "1", Max: "50", Env: "RECONCILE_MIN_ROWS",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},
	{Key: KeyReconcileMissedPasses, Group: "reconcile", Label: "Missed passes",
		Description: "Consecutive complete passes that must miss a listing before it is deactivated.",
		Type:        TypeInt, Default: "2", Min: "1", Max: "20", Env: "RECONCILE_MISSED_PASSES",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmBelowDefault},

	// Retention expiry.
	{Key: KeyExpiryMode, Group: "expiry", Label: "Expiry mode",
		Description: "Hide listings their source stopped showing. enforce: hide (within the breaker); dry_run: measure only; off: skip the sweep.",
		Type:        TypeEnum, Enum: modes, Default: "enforce", Env: "RETENTION_EXPIRE_MODE",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, Confirm: true},
	{Key: KeyExpiryInterval, Group: "expiry", Label: "Sweep interval",
		Description: "Pause between expiry sweeps.",
		Type:        TypeDuration, Default: "1h", Min: "1m", Max: "24h", Env: "RETENTION_EXPIRE_INTERVAL",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmBelowDefault},
	{Key: KeyExpiryMinAge, Group: "expiry", Label: "Minimum unseen age",
		Description: "A listing unseen for less than this is never expired.",
		Type:        TypeDuration, Default: "168h", Min: "72h", Max: "8760h", Env: "RETENTION_EXPIRE_MIN_AGE",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmBelowDefault},
	{Key: KeyExpiryMissedRuns, Group: "expiry", Label: "Missed runs",
		Description: "Completed, untruncated crawls that must have missed a listing (besides the minimum age).",
		Type:        TypeInt, Default: "2", Min: "1", Max: "20", Env: "RETENTION_EXPIRE_MISSED_RUNS",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmBelowDefault},
	{Key: KeyExpiryMaxAge, Group: "expiry", Label: "Maximum unseen age",
		Description: "A listing unseen this long is expired whatever its crawl history, if its source is healthy or has been paused as long. 0 disables the rule.",
		Type:        TypeDuration, Default: "720h", Min: "168h", Max: "8760h", Env: "RETENTION_EXPIRE_MAX_AGE",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmBelowDefault, AllowZero: true},
	{Key: KeyExpiryMaxFraction, Group: "expiry", Label: "Breaker: max share",
		Description: "A sweep that would hide more than this share of a source's listings leaves the source alone (parked).",
		Type:        TypeFloat, Default: "0.3", Min: "0.01", Max: "0.5", Env: "RETENTION_EXPIRE_MAX_FRACTION",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},
	{Key: KeyExpiryMaxRows, Group: "expiry", Label: "Breaker: max rows",
		Description: "A sweep that would hide more than this many of a source's listings parks the source.",
		Type:        TypeInt, Default: "500", Min: "1", Max: "100000", Env: "RETENTION_EXPIRE_MAX_ROWS",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},
	{Key: KeyExpiryMinRows, Group: "expiry", Label: "Breaker: min rows",
		Description: "The share rule only parks a source that would lose at least this many listings. At most 50, and at most the max rows.",
		Type:        TypeInt, Default: "5", Min: "1", Max: "50", Env: "RETENTION_EXPIRE_MIN_ROWS",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},
	{Key: KeyExpiryMaxTotal, Group: "expiry", Label: "Max hidden per sweep",
		Description: "Listings one sweep may hide across all sources; the rest wait for the next sweep.",
		Type:        TypeInt, Default: "1000", Min: "1", Max: "100000", Env: "RETENTION_EXPIRE_MAX_TOTAL",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},

	{Key: KeyExpiryClosedGrace, Group: "expiry", Label: "Closed-source grace",
		Description: "How long a source on the crawl opt-out list (crawling, not stopped) waits before its listings are parked for an operator to release (nothing is taken down automatically). 0 disables the rule.",
		Type:        TypeDuration, Default: "336h", Min: "72h", Max: "2160h", Env: "RETENTION_EXPIRE_CLOSED_GRACE",
		Consumers: []string{consumerWorker}, Apply: ApplyLive, ConfirmWhen: ConfirmBelowDefault, AllowZero: true},

	// Crawler.
	{Key: KeyCrawlSliceMaxPages, Group: "crawl", Label: "Pages per slice",
		Description: "Pages one crawl slice fetches before it hands the run to a continuation.",
		Type:        TypeInt, Default: "50", Min: "1", Max: "500", Env: "CRAWL_SLICE_MAX_PAGES",
		Consumers: []string{consumerCrawler}, Apply: ApplyLive},
	{Key: KeyCrawlWorldwideShare, Group: "crawl", Label: "Worldwide share (%)",
		Description: "Share of the jobs outside Africa kept from the global boards that used to keep African jobs only. African jobs always stay, and so do sources already crawled in full. Raising it adds jobs (more pages, rows and AI calls) over the next pass of each source; lowering it takes the extra ones down.",
		Type:        TypeInt, Default: "10", Min: "0", Max: "100", Env: "CRAWL_WORLDWIDE_SHARE",
		Consumers: []string{consumerCrawler}, Apply: ApplyLive, ConfirmWhen: ConfirmAboveDefault},
	{Key: KeyCrawlOverdueBatch, Group: "crawl", Label: "Overdue sweep batch",
		Description: "Overdue sources one catch-up sweep dispatches.",
		Type:        TypeInt, Default: "25", Min: "1", Max: "500", Env: "CRAWL_OVERDUE_BATCH",
		Consumers: []string{consumerCrawler}, Apply: ApplyLive},
	{Key: KeyCrawlRunWatchdogBatch, Group: "crawl", Label: "Run watchdog batch",
		Description: "Lapsed crawl runs one watchdog sweep re-drives.",
		Type:        TypeInt, Default: "50", Min: "1", Max: "500", Env: "CRAWL_RUN_WATCHDOG_BATCH",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart},
	{Key: KeyCrawlRunStuckAttempts, Group: "crawl", Label: "Stuck run attempts",
		Description: "Re-drives after which a crawl run is failed as stuck. 0 never fails a run as stuck.",
		Type:        TypeInt, Default: "5", Min: "0", Max: "50", Env: "CRAWL_RUN_STUCK_MAX_ATTEMPTS",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart},
	{Key: KeyCrawlSliceMaxSeconds, Group: "crawl", Label: "Seconds per slice",
		Description: "Wall-clock budget of one crawl slice. It also sizes the run lease, so it applies at restart.",
		Type:        TypeInt, Default: "120", Min: "10", Max: "900", Env: "CRAWL_SLICE_MAX_SECONDS",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart},
	{Key: KeyCrawlHostInterval, Group: "crawl", Label: "Per-host spacing",
		Description: "Minimum gap between two requests to the same host, across all sources. A recipe's delay_ms can only lengthen it.",
		Type:        TypeDuration, Default: "1s", Min: "250ms", Max: "60s", Env: "CRAWL_HOST_INTERVAL",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart, ConfirmWhen: ConfirmBelowDefault},
	{Key: KeyIngestMaxPending, Group: "crawl", Label: "Ingest backpressure: pending",
		Description: "Crawls pause while this many ingest rows are pending.",
		Type:        TypeInt, Default: "100000", Min: "1000", Max: "10000000", Env: "INGEST_MAX_PENDING",
		Consumers: []string{consumerCrawler, consumerFrontier}, Apply: ApplyRestart},
	{Key: KeyIngestMaxOldestAge, Group: "crawl", Label: "Ingest backpressure: oldest",
		Description: "Crawls pause while the oldest pending ingest row is older than this.",
		Type:        TypeDuration, Default: "30m", Min: "1m", Max: "24h", Env: "INGEST_MAX_OLDEST_AGE",
		Consumers: []string{consumerCrawler, consumerFrontier}, Apply: ApplyRestart},
	{Key: KeyRecipeBackfillLimit, Group: "recipe", Label: "Recipe backfill batch",
		Description: "Recipe-less sources one recipe backfill tick queues for generation.",
		Type:        TypeInt, Default: "25", Min: "1", Max: "500", Env: "RECIPE_BACKFILL_LIMIT",
		Consumers: []string{consumerCrawler}, Apply: ApplyLive},
	{Key: KeyRecipeRegenRejectRate, Group: "recipe", Label: "Regenerate at reject rate",
		Description: "A recipe-driven source whose page reject rate crosses this is queued for a new recipe.",
		Type:        TypeFloat, Default: "0.5", Min: "0.05", Max: "1", Env: "RECIPE_REGEN_REJECT_RATE",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart},
	{Key: KeyRecipeRegenMinPages, Group: "recipe", Label: "Regenerate after pages",
		Description: "Pages a source must have crawled before its reject rate can trigger regeneration.",
		Type:        TypeInt, Default: "20", Min: "1", Max: "1000", Env: "RECIPE_REGEN_MIN_PAGES",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart},
	{Key: KeyRecipePassThreshold, Group: "recipe", Label: "Recipe pass threshold",
		Description: "Share of sample pages a generated recipe must extract correctly to be activated.",
		Type:        TypeFloat, Default: "0.8", Min: "0.1", Max: "1", Env: "RECIPE_PASS_THRESHOLD",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart},
	{Key: KeyRecipeSampleCount, Group: "recipe", Label: "Recipe sample pages",
		Description: "Detail pages recipe generation validates against.",
		Type:        TypeInt, Default: "4", Min: "1", Max: "20", Env: "RECIPE_SAMPLE_COUNT",
		Consumers: []string{consumerCrawler}, Apply: ApplyRestart},
	{Key: KeyInferenceMaxConcurrency, Group: "inference", Label: "Inference concurrency",
		Description: "Simultaneous chat-model calls per process (extraction, peel, recipe generation). Shares the GPU with seeker chat. 0 removes the limit.",
		Type:        TypeInt, Default: "2", Min: "0", Max: "64", Env: "INFERENCE_MAX_CONCURRENCY",
		Consumers: []string{consumerCrawler, consumerFrontier}, Apply: ApplyRestart, ConfirmWhen: ConfirmZero},

	// Frontier worker.
	{Key: KeyFrontierDequeueBatch, Group: "frontier", Label: "Dequeue batch",
		Description: "Frontier URLs one tick claims.",
		Type:        TypeInt, Default: "5", Min: "1", Max: "100", Env: "DEQUEUE_BATCH",
		Consumers: []string{consumerFrontier}, Apply: ApplyRestart},
	{Key: KeyFrontierMaxAttempts, Group: "frontier", Label: "URL attempts",
		Description: "Fetch attempts before a frontier URL is given up.",
		Type:        TypeInt, Default: "5", Min: "1", Max: "20", Env: "MAX_ATTEMPTS",
		Consumers: []string{consumerFrontier}, Apply: ApplyRestart},
	{Key: KeyFrontierIdleTick, Group: "frontier", Label: "Idle tick (seconds)",
		Description: "How often an idle frontier worker polls for due URLs.",
		Type:        TypeInt, Default: "5", Min: "1", Max: "600", Env: "IDLE_TICK_SECONDS",
		Consumers: []string{consumerFrontier}, Apply: ApplyRestart},

	// Ingest worker.
	{Key: KeyWorkerBatchSize, Group: "worker", Label: "Ingest batch",
		Description: "Ingest rows one worker claim takes.",
		Type:        TypeInt, Default: "100", Min: "1", Max: "1000", Env: "POSTGRES_BATCH_SIZE",
		Consumers: []string{consumerWorker}, Apply: ApplyRestart},
	{Key: KeyWorkerConcurrency, Group: "worker", Label: "Ingest concurrency",
		Description: "Ingest rows a worker processes at once.",
		Type:        TypeInt, Default: "8", Min: "1", Max: "64", Env: "POSTGRES_CONCURRENCY",
		Consumers: []string{consumerWorker}, Apply: ApplyRestart},
	{Key: KeyWorkerMaxAttempts, Group: "worker", Label: "Ingest attempts",
		Description: "Attempts before an ingest row is dead-lettered.",
		Type:        TypeInt, Default: "10", Min: "1", Max: "50", Env: "POSTGRES_MAX_ATTEMPTS",
		Consumers: []string{consumerWorker}, Apply: ApplyRestart},
	{Key: KeyEmbeddingConcurrency, Group: "worker", Label: "Embedding concurrency",
		Description: "Simultaneous embedding calls per worker. Shares the GPU with the chat model. 0 removes the limit.",
		Type:        TypeInt, Default: "4", Min: "0", Max: "64", Env: "EMBEDDING_MAX_CONCURRENCY",
		Consumers: []string{consumerWorker}, Apply: ApplyRestart},
}

var byKey = func() map[string]Def {
	m := make(map[string]Def, len(defs))
	for _, d := range defs {
		if _, dup := m[d.Key]; dup {
			panic("crawlsettings: duplicate key " + d.Key)
		}
		m[d.Key] = d
	}
	return m
}()

// Defs returns every setting definition, in display order.
func Defs() []Def { return slices.Clone(defs) }

// Lookup returns the definition of key.
func Lookup(key string) (Def, bool) {
	d, ok := byKey[key]
	return d, ok
}

// Normalize validates raw against d and returns its canonical form (the
// string stored and compared).
func (d Def) Normalize(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	switch d.Type {
	case TypeEnum:
		v = strings.ToLower(v)
		if !slices.Contains(d.Enum, v) {
			return "", fmt.Errorf("%s: %q is not one of %s", d.Key, raw, strings.Join(d.Enum, ", "))
		}
		return v, nil
	case TypeBool:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return "", fmt.Errorf("%s: %q is not true or false", d.Key, raw)
		}
		return strconv.FormatBool(b), nil
	case TypeInt:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%s: %q is not a whole number", d.Key, raw)
		}
		if n == 0 && d.AllowZero {
			return "0", nil
		}
		if err := d.checkRange(float64(n), strconv.FormatInt(n, 10)); err != nil {
			return "", err
		}
		return strconv.FormatInt(n, 10), nil
	case TypeFloat:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return "", fmt.Errorf("%s: %q is not a number", d.Key, raw)
		}
		s := strconv.FormatFloat(f, 'f', -1, 64)
		if err := d.checkRange(f, s); err != nil {
			return "", err
		}
		return s, nil
	case TypeDuration:
		dur, err := time.ParseDuration(v)
		if err != nil {
			return "", fmt.Errorf("%s: %q is not a duration (e.g. 90s, 15m, 48h)", d.Key, raw)
		}
		if dur == 0 && d.AllowZero {
			return "0s", nil
		}
		if err := d.checkDurationRange(dur); err != nil {
			return "", err
		}
		return formatDuration(dur), nil
	default:
		return "", fmt.Errorf("%s: unsupported type %q", d.Key, d.Type)
	}
}

func (d Def) checkRange(v float64, shown string) error {
	if d.Min != "" {
		if lo, err := strconv.ParseFloat(d.Min, 64); err == nil && v < lo {
			return fmt.Errorf("%s: %s is below the minimum %s", d.Key, shown, d.Min)
		}
	}
	if d.Max != "" {
		if hi, err := strconv.ParseFloat(d.Max, 64); err == nil && v > hi {
			return fmt.Errorf("%s: %s is above the maximum %s", d.Key, shown, d.Max)
		}
	}
	return nil
}

func (d Def) checkDurationRange(v time.Duration) error {
	if d.Min != "" {
		if lo, err := time.ParseDuration(d.Min); err == nil && v < lo {
			return fmt.Errorf("%s: %s is below the minimum %s", d.Key, v, d.Min)
		}
	}
	if d.Max != "" {
		if hi, err := time.ParseDuration(d.Max); err == nil && v > hi {
			return fmt.Errorf("%s: %s is above the maximum %s", d.Key, v, d.Max)
		}
	}
	return nil
}

// formatDuration is time.Duration.String without trailing zero units
// ("48h0m0s" is "48h", "1m0s" is "1m"), the form operators type.
func formatDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// NeedsConfirm reports whether setting norm (a Normalize result) needs an
// explicit confirmation: a Confirm switch, or a value that loosens the
// knob's safety rule beyond its default (ConfirmWhen).
func (d Def) NeedsConfirm(norm string) bool {
	if d.Confirm {
		return true
	}
	if d.ConfirmWhen == "" {
		return false
	}
	v, ok := d.number(norm)
	def, okDef := d.number(d.Default)
	if !ok || !okDef {
		return false
	}
	switch d.ConfirmWhen {
	case ConfirmBelowDefault:
		if v == 0 && d.AllowZero {
			return false // 0 disables the rule: stricter, not looser
		}
		return v < def
	case ConfirmAboveDefault:
		return v > def
	case ConfirmZero:
		return v == 0
	}
	return false
}

// number reads a canonical int, float or duration value as a float64.
func (d Def) number(v string) (float64, bool) {
	switch d.Type {
	case TypeInt, TypeFloat:
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil
	case TypeDuration:
		dur, err := time.ParseDuration(v)
		return float64(dur), err == nil
	}
	return 0, false
}
