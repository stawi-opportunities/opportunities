package v1

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/fairness"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// FairnessReportReader computes aggregate fairness reports
// (*fairness.Store).
type FairnessReportReader interface {
	Report(ctx context.Context, days int) (fairness.Report, error)
}

// FairnessReportDeps bundles the admin fairness report handler's inputs.
type FairnessReportDeps struct {
	Store FairnessReportReader
}

// FairnessReportHandler serves GET /_admin/fairness/report?days=90. It returns
// aggregate-only fairness metrics with k>=5 suppression, coverage, gaps and
// auditable mitigation candidates. No candidate identifiers or listing
// identities are returned.
func FairnessReportHandler(deps FairnessReportDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		if deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "fairness report unavailable")
			return
		}
		days, ok := windowDays(r, fairness.DefaultWindowDays)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_days", "days must be 1..365")
			return
		}
		report, err := deps.Store.Report(r.Context(), days)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/fairness/report: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "fairness_report_failed", "could not compute fairness report")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(report)
	}
}
