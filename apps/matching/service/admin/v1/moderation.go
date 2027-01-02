package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

// ScamSweepRunner runs one bounded scam moderation sweep. *moderation.ScamService
// implements it.
type ScamSweepRunner interface {
	Sweep(ctx context.Context, limit int) (moderation.ScamSweepResult, error)
}

// ScamSweepDeps bundles POST /_admin/moderation/scam-sweep.
type ScamSweepDeps struct {
	Runner ScamSweepRunner
}

type scamSweepResponse struct {
	OK        bool `json:"ok"`
	Scanned   int  `json:"scanned"`
	Removed   int  `json:"removed"`
	Unchanged int  `json:"unchanged"`
	Failures  int  `json:"failures"`
	Within24h int  `json:"within_24h"`
}

// ScamSweepHandler serves POST /_admin/moderation/scam-sweep (Trustage,
// definitions/trustage/moderation-scam-sweep.json). One bounded pass removes
// live listings whose scam classification or three-flag threshold confirms
// them, recording reasons, scores and handling times. Overlapping passes are
// idempotent through the conditional listing update.
func ScamSweepHandler(deps ScamSweepDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "scam sweep unavailable")
			return
		}
		limit, ok := scamLimitParam(r)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_limit", "limit must be 1..500")
			return
		}
		res, err := deps.Runner.Sweep(r.Context(), limit)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/moderation/scam-sweep: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "scam_sweep_failed", "scam sweep pass failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(scamSweepResponse{
			OK: true, Scanned: res.Scanned, Removed: res.Removed,
			Unchanged: res.Unchanged, Failures: res.Failures, Within24h: res.Within24h,
		})
	}
}

func scamLimitParam(r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return moderation.ScamSweepDefaultLimit, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > moderation.ScamSweepMaxLimit {
		return 0, false
	}
	return n, true
}

// ScamMetricsRunner reads recorded scam handling metrics.
// *moderation.ScamService implements it.
type ScamMetricsRunner interface {
	Metrics(ctx context.Context, since time.Time) (moderation.ScamMetrics, error)
}

// ScamMetricsDeps bundles GET /_admin/moderation/scam/metrics.
type ScamMetricsDeps struct {
	Runner ScamMetricsRunner
	Now    func() time.Time
}

// ScamMetricsHandler serves GET /_admin/moderation/scam/metrics?days=30.
// Figures come only from recorded removal metadata; a window with no
// records reports zeros.
func ScamMetricsHandler(deps ScamMetricsDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "scam metrics unavailable")
			return
		}
		days := 30
		if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 365 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_days", "days must be 1..365")
				return
			}
			days = n
		}
		now := time.Now
		if deps.Now != nil {
			now = deps.Now
		}
		since := now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
		m, err := deps.Runner.Metrics(r.Context(), since)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/moderation/scam/metrics: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "scam_metrics_failed", "scam metrics failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m)
	}
}
