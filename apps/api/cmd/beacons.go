// apps/api/cmd/beacons.go
//
// View / apply beacons + the public stats endpoint that surfaces the
// Valkey-backed counters. Counter writes are best-effort: the analytics
// log to OpenObserve is always shipped (even when Valkey is unavailable)
// so analytics queries have an authoritative source even when the read
// path counters happen to lag.
package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/analytics"
	"github.com/stawi-opportunities/opportunities/pkg/counters"
)

// corsBeaconPreflight is the shared OPTIONS handler for the
// `sendBeacon`-friendly POST endpoints. Same headers as the original
// view beacon — kept in one place so the view + apply paths can't
// drift.
func corsBeaconPreflight(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "3600")
	w.WriteHeader(http.StatusNoContent)
}

// viewBeaconHandler is POST /jobs/{slug}/view. Increments the Valkey
// view counters (best-effort) and ships an analytics event to
// OpenObserve. Returns 204 unconditionally — the beacon contract is
// fire-and-forget.
func viewBeaconHandler(an *analytics.Client, ct *beaconCounters) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		slug := req.PathValue("slug")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if slug == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if an != nil {
			an.Send(req.Context(), "opportunities_views", buildBeaconEvent(req, slug, "server_view"))
		}
		ct.incr(req.Context(), counterView, slug)
		w.WriteHeader(http.StatusNoContent)
	}
}

// applyBeaconHandler is POST /opportunities/{slug}/apply. Mirror of
// viewBeaconHandler: counter + OpenObserve, both best-effort.
func applyBeaconHandler(an *analytics.Client, ct *beaconCounters) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		slug := req.PathValue("slug")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if slug == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if an != nil {
			an.Send(req.Context(), "opportunity_applies", buildBeaconEvent(req, slug, "server_apply"))
		}
		ct.incr(req.Context(), counterApply, slug)
		w.WriteHeader(http.StatusNoContent)
	}
}

// buildBeaconEvent constructs the canonical event shape both view and
// apply beacons ship. Keeping the event-shape identical between the
// two streams means the OpenObserve dashboard can use one query
// template across both — only the stream name changes.
func buildBeaconEvent(req *http.Request, slug, eventName string) map[string]any {
	evt := map[string]any{
		"event":      eventName,
		"slug":       slug,
		"ip_hash":    hashIP(req),
		"user_agent": req.Header.Get("User-Agent"),
		"referer":    req.Header.Get("Referer"),
		"cf_country": req.Header.Get("CF-IPCountry"),
		"cf_ray":     req.Header.Get("CF-Ray"),
	}
	if profileID := profileIDFromJWT(req); profileID != "" {
		evt["profile_id"] = profileID
	}
	return evt
}

// Counter kinds a beacon bumps.
const (
	counterView  = "view"
	counterApply = "apply"
)

// beaconCounters bumps the Valkey view/apply counters off the request
// path. Each increment is a job on Frame's bounded worker pool, run under
// the service's lifetime context: a beacon returns 204 without waiting on
// Valkey, a full pool drops the increment instead of piling up goroutines,
// and shutdown cancels work still queued. The OpenObserve event is the
// analytics source of truth, so a dropped increment only makes the live
// counter lag.
type beaconCounters struct {
	ctx  context.Context
	ct   *counters.Counters
	work workerpool.Manager
}

// newBeaconCounters returns nil (every incr a no-op) when ct is nil.
func newBeaconCounters(ctx context.Context, ct *counters.Counters, work workerpool.Manager) *beaconCounters {
	if ct == nil {
		return nil
	}
	return &beaconCounters{ctx: ctx, ct: ct, work: work}
}

// incr schedules one counter increment. reqCtx is only used for logging.
func (b *beaconCounters) incr(reqCtx context.Context, kind, slug string) {
	if b == nil {
		return
	}
	job := workerpool.NewJobWithBufferAndRetry(func(ctx context.Context, _ workerpool.JobResultPipe[struct{}]) error {
		var err error
		switch kind {
		case counterView:
			err = b.ct.IncrView(ctx, slug)
		case counterApply:
			err = b.ct.IncrApply(ctx, slug)
		}
		if err != nil {
			util.Log(ctx).WithError(err).
				WithField("slug", slug).
				WithField("kind", kind).
				Debug("counter incr failed")
		}
		return nil
	}, 1, 0)
	if err := workerpool.SubmitJob(b.ctx, b.work, job); err != nil {
		util.Log(reqCtx).WithError(err).
			WithField("slug", slug).
			WithField("kind", kind).
			Debug("counter incr dropped")
	}
}

// statsHandler is GET /opportunities/{slug}/stats. Returns the four
// counters; missing keys count as zero. When ct is nil the response
// is the well-formed all-zero shape so callers can render a "no data
// yet" state without branching on a 503.
func statsHandler(ct *counters.Counters) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		slug := req.PathValue("slug")
		w.Header().Set("Cache-Control", "public, max-age=15")
		w.Header().Set("Content-Type", "application/json")
		if slug == "" {
			http.Error(w, `{"error":"slug required"}`, http.StatusBadRequest)
			return
		}
		stats := counters.Stats{}
		if ct != nil {
			s, err := ct.GetStats(req.Context(), slug)
			if err != nil {
				util.Log(req.Context()).WithError(err).
					WithField("slug", slug).
					Warn("stats lookup failed")
			} else {
				stats = s
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"slug":          slug,
			"views_total":   stats.ViewsTotal,
			"views_24h":     stats.Views24h,
			"applies_total": stats.AppliesTotal,
			"applies_24h":   stats.Applies24h,
		})
	}
}
