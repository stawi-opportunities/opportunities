package v1

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/fairness"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// PublicFairnessReportReader computes aggregate fairness reports
// (*fairness.Store).
type PublicFairnessReportReader interface {
	Report(ctx context.Context, days int) (fairness.Report, error)
}

// PublicFairnessDeps bundles the public fairness report handler's inputs.
type PublicFairnessDeps struct {
	Store PublicFairnessReportReader
}

// PublicFairnessReportHandler serves GET /public/fairness-report?days=90:
// the published aggregate fairness report, including the truthful insufficient
// data status when suppression or coverage prevents a measured gap. It
// returns aggregate counters only (k>=5 suppression) and no candidate or
// listing identifiers.
func PublicFairnessReportHandler(deps PublicFairnessDeps) http.HandlerFunc {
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
		days := fairness.DefaultWindowDays
		if raw := r.URL.Query().Get("days"); raw != "" {
			n, ok := parseFairnessDays(raw)
			if !ok {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_days", "days must be 1..365")
				return
			}
			days = n
		}
		report, err := deps.Store.Report(r.Context(), days)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("public/fairness-report: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "fairness_report_failed", "could not load fairness report")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(report)
	}
}

func parseFairnessDays(raw string) (int, bool) {
	n := 0
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
		if n > fairness.MaximumWindowDays {
			return 0, false
		}
	}
	if n < 1 {
		return 0, false
	}
	return n, true
}
