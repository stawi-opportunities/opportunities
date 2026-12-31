package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// OutcomeMetricsReader is the aggregate outcome read surface
// (*applications.OutcomeStore).
type OutcomeMetricsReader interface {
	Metrics(ctx context.Context, since, until time.Time) (applications.OutcomeMetrics, error)
}

// OutcomeMetricsDeps bundles the admin outcome metrics handler's inputs.
type OutcomeMetricsDeps struct {
	Store OutcomeMetricsReader
	Now   func() time.Time
}

func (d OutcomeMetricsDeps) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

// OutcomeMetricsHandler serves GET /_admin/applications/outcomes/metrics
// ?days=30: privacy-safe placement funnel aggregates by source, outcome and
// verification, conversion rates and time-to-response/interview. It returns
// no candidate identifiers or employer-private fields.
func OutcomeMetricsHandler(deps OutcomeMetricsDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "outcome metrics unavailable")
			return
		}
		days, ok := windowDays(r, 30)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_days", "days must be 1..365")
			return
		}
		until := deps.now()
		since := until.Add(-time.Duration(days) * 24 * time.Hour)
		m, err := deps.Store.Metrics(r.Context(), since, until)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/applications/outcomes/metrics: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "metrics_failed", "could not compute outcome metrics")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(m)
	}
}
