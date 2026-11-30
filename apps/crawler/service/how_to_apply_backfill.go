package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// HowToApplyBackfillDeps wires POST /admin/how-to-apply/backfill.
// Peeler is *extraction.Extractor pointed at NVIDIA Build in production:
//
//	INFERENCE_BASE_URL=https://integrate.api.nvidia.com
//	INFERENCE_MODEL=meta/llama-3.1-8b-instruct
//	INFERENCE_API_KEY from Vault nvidia_api_key
type HowToApplyBackfillDeps struct {
	// DB holds the opportunities table (the product database; see
	// howtoapply.ResolveTargetDB). Nil when unavailable.
	DB *sql.DB
	// Unavailable explains why DB is nil; it is returned with 503.
	Unavailable string
	Peeler      howtoapply.Peeler
	// Limit is the default max rows per tick when the request omits limit
	// (HOW_TO_APPLY_BACKFILL_LIMIT).
	Limit int
	// Concurrency is how many rows a tick peels at once
	// (HOW_TO_APPLY_BACKFILL_CONCURRENCY).
	Concurrency int
	// LimitFn, ConcurrencyFn and IntervalFn, when set, are read on every
	// tick instead of the fixed values (runtime settings: how_to_apply.*).
	LimitFn       IntFn
	ConcurrencyFn IntFn
	IntervalFn    func() time.Duration
}

func (d HowToApplyBackfillDeps) limit() int {
	if n := d.LimitFn.resolve(d.Limit); n > 0 {
		return n
	}
	return 25
}

func (d HowToApplyBackfillDeps) concurrency() int { return d.ConcurrencyFn.resolve(d.Concurrency) }

// backfillResponse is the tick result plus the remaining backlog.
type backfillResponse struct {
	howtoapply.Result
	Backlog *howtoapply.Backlog `json:"backlog,omitempty"`
}

// HowToApplyBackfillHandler peels a batch of opportunity descriptions via
// the shared inference client (NVIDIA Build). Trustage fires this on a
// schedule so historical rows get how_to_apply without a one-shot CLI.
//
//	POST /admin/how-to-apply/backfill?limit=25&force=false
//	→ 200 { scanned, peeled, none, skipped, failed, unavailable, backlog: {pending, stale, legacy} }
//	→ 503 when INFERENCE_* is unset
func HowToApplyBackfillHandler(deps HowToApplyBackfillDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		if deps.DB == nil {
			reason := deps.Unavailable
			if reason == "" {
				reason = "database not configured"
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": reason})
			return
		}
		if deps.Peeler == nil {
			http.Error(w, `{"error":"inference not configured (set INFERENCE_* / NVIDIA Build)"}`, http.StatusServiceUnavailable)
			return
		}
		opts := howtoapply.BackfillOptions{
			Limit:       deps.limit(),
			Concurrency: deps.concurrency(),
			Force:       r.URL.Query().Get("force") == "true" || r.URL.Query().Get("force") == "1",
			DryRun:      r.URL.Query().Get("dry_run") == "true",
		}
		if opts.Limit <= 0 {
			opts.Limit = 25
		}
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
				opts.Limit = n
			}
		}
		started := time.Now()
		res, err := howtoapply.Run(ctx, deps.DB, deps.Peeler, opts)
		if err != nil {
			log.WithError(err).Error("how-to-apply backfill failed")
			http.Error(w, `{"error":"backfill failed"}`, http.StatusBadGateway)
			return
		}
		out := backfillResponse{Result: res, Backlog: reportBackfillTick(ctx, deps.DB, res, "http", time.Since(started))}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// reportBackfillTick logs a tick with the backlog left and records the
// backlog gauge. It returns nil when the backlog could not be counted.
func reportBackfillTick(ctx context.Context, db *sql.DB, res howtoapply.Result, driver string, took time.Duration) *howtoapply.Backlog {
	log := util.Log(ctx)
	entry := log.WithField("driver", driver).WithField("scanned", res.Scanned).WithField("peeled", res.Peeled).
		WithField("none", res.None).WithField("skipped", res.Skipped).WithField("failed", res.Failed).
		WithField("unavailable", res.Unavailable).WithField("outage", res.Outage).
		WithField("took", took.Round(time.Millisecond).String())
	if took > 0 && res.Scanned > 0 {
		entry = entry.WithField("rows_per_min", float64(res.Scanned)/took.Minutes())
	}
	backlog, err := howtoapply.CountBacklog(ctx, db)
	if err != nil {
		log.WithError(err).Warn("how-to-apply backfill: backlog count failed")
		entry.Info("how-to-apply backfill tick")
		return nil
	}
	telemetry.RecordHowToApplyBacklog("pending", backlog.Pending)
	telemetry.RecordHowToApplyBacklog("stale", backlog.Stale)
	telemetry.RecordHowToApplyBacklog("legacy", backlog.Legacy)
	entry.WithField("backlog_pending", backlog.Pending).WithField("backlog_stale", backlog.Stale).
		WithField("backlog_legacy", backlog.Legacy).WithField("backlog_total", backlog.Total()).
		Info("how-to-apply backfill tick")
	return &backlog
}

// RunHowToApplyBackfillLoop peels the backlog from inside the crawler
// (HOW_TO_APPLY_BACKFILL_INTERVAL). A tick whose peels and failures fill
// the limit means more is waiting, so the next one starts at once;
// otherwise the loop waits interval. Rows are claimed with a lease, so this loop, the Trustage tick
// and other replicas never peel the same row, and the inference semaphore
// (INFERENCE_MAX_CONCURRENCY) still bounds the model calls.
//
// With deps.IntervalFn the interval and limit are re-read every tick; an
// interval of 0 pauses the loop (it re-checks every pausedRecheck).
func RunHowToApplyBackfillLoop(ctx context.Context, deps HowToApplyBackfillDeps, interval time.Duration) error {
	intervalFn := func() time.Duration { return interval }
	if deps.IntervalFn != nil {
		intervalFn = deps.IntervalFn
	}
	tick := func(ctx context.Context) (howtoapply.Result, error) {
		started := time.Now()
		res, err := howtoapply.Run(ctx, deps.DB, deps.Peeler, howtoapply.BackfillOptions{Limit: deps.limit(), Concurrency: deps.concurrency()})
		if err == nil {
			reportBackfillTick(ctx, deps.DB, res, "loop", time.Since(started))
		}
		return res, err
	}
	first := intervalFn()
	if first <= 0 {
		first = pausedRecheck
	}
	return runHowToApplyBackfillLoopFn(ctx, tick, deps.limit, intervalFn, first, backfillMaxBackoff)
}

// pausedRecheck is how often a paused backfill loop (interval 0) re-reads
// its interval.
var pausedRecheck = time.Minute

// runHowToApplyBackfillLoop runs tick until ctx ends: back to back while a
// tick's verdicts (peeled or none) and failures fill the limit, else every
// interval. An outage
// tick (Result.Outage: different rows unavailable, or auth/config) backs off
// exponentially (backfillBackoff) up to maxBackoff, so an outage neither
// spins the loop nor walks the backlog. The first tick runs after firstDelay.
func runHowToApplyBackfillLoop(ctx context.Context, tick func(context.Context) (howtoapply.Result, error), limit int, interval, firstDelay, maxBackoff time.Duration) error {
	return runHowToApplyBackfillLoopFn(ctx, tick, func() int { return limit }, func() time.Duration { return interval }, firstDelay, maxBackoff)
}

// runHowToApplyBackfillLoopFn is runHowToApplyBackfillLoop with the limit
// and interval read before every tick. A non-positive interval pauses the
// loop: no tick runs, and the interval is re-read every pausedRecheck.
func runHowToApplyBackfillLoopFn(ctx context.Context, tick func(context.Context) (howtoapply.Result, error), limitFn func() int, intervalFn func() time.Duration, firstDelay, maxBackoff time.Duration) error {
	timer := time.NewTimer(firstDelay)
	defer timer.Stop()
	outages := 0
	var outageSince time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		interval := intervalFn()
		if interval <= 0 {
			timer.Reset(pausedRecheck)
			continue
		}
		limit := limitFn()
		res, err := tick(ctx)
		next := interval
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			outages = 0
			util.Log(ctx).WithError(err).Error("how-to-apply backfill loop: tick failed")
		case res.Outage:
			if outages == 0 {
				outageSince = time.Now()
			}
			outages++
			next = backfillBackoff(interval, outages, maxBackoff)
			entry := util.Log(ctx).WithField("outage_ticks", outages).WithField("next_in", next.String()).
				WithField("outage_for", time.Since(outageSince).Round(time.Second).String())
			if outageEscalated(outageSince, time.Now()) {
				// Alert: inference has been unavailable to the backfill for
				// over an hour (docs/ops/crawl-pipeline.md).
				entry.Error("how-to-apply backfill loop: inference unavailable for over an hour; backing off")
			} else {
				entry.Warn("how-to-apply backfill loop: inference unavailable; backing off")
			}
		case res.ModelWork() >= limit:
			// A full tick of verdicts means more is waiting. A "none"
			// verdict is model work like a peel: the row left the backlog.
			// Skipped rows (too short, marked done) are not: re-running on
			// them would spin.
			outages = 0
			next = 0
		default:
			outages = 0
		}
		timer.Reset(next)
	}
}

// backfillBackoff is the wait after outages consecutive outage ticks:
// interval doubled per tick, capped at maxBackoff.
func backfillBackoff(interval time.Duration, outages int, maxBackoff time.Duration) time.Duration {
	wait := interval
	for range outages {
		if wait >= maxBackoff/2 {
			return max(maxBackoff, interval)
		}
		wait *= 2
	}
	return min(wait, max(maxBackoff, interval))
}

// outageEscalation is how long an outage lasts before the loop logs it at
// Error (the alert).
const outageEscalation = time.Hour

func outageEscalated(since, now time.Time) bool { return now.Sub(since) > outageEscalation }

// backfillMaxBackoff caps the in-process loop's outage backoff.
const backfillMaxBackoff = 30 * time.Minute

// HowToApplyBacklogHandler reports the rows waiting for a peel, for
// operators deciding when HOW_TO_APPLY_UNPEELED_MODE can move to hold.
//
//	GET /admin/how-to-apply/backlog → 200 {pending, stale, legacy, total}
func HowToApplyBacklogHandler(db *sql.DB, unavailable string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if db == nil {
			msg := unavailable
			if msg == "" {
				msg = "database not configured"
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
			return
		}
		b, err := howtoapply.CountBacklog(r.Context(), db)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("how-to-apply backlog count failed")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "backlog count failed"})
			return
		}
		_ = json.NewEncoder(w).Encode(struct {
			howtoapply.Backlog
			Total int64 `json:"total"`
		}{b, b.Total()})
	}
}
