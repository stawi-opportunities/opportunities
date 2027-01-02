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
	"github.com/stawi-opportunities/opportunities/pkg/scamguarantee"
)

// ScamGuaranteeSweeper runs one bounded scam-job guarantee pass.
// *scamguarantee.Service implements it.
type ScamGuaranteeSweeper interface {
	Sweep(ctx context.Context, limit int) (scamguarantee.SweepResult, error)
}

// ScamGuaranteeSweepDeps bundles POST /_admin/moderation/scam-guarantee/sweep.
type ScamGuaranteeSweepDeps struct {
	Runner ScamGuaranteeSweeper
}

// ScamGuaranteeSweepHandler serves POST /_admin/moderation/scam-guarantee/sweep
// (Trustage). One bounded pass retries due cases and catches recently confirmed
// scam listings. Overlapping passes are safe through claim leases and unique
// idempotency keys.
func ScamGuaranteeSweepHandler(deps ScamGuaranteeSweepDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "scam guarantee sweep unavailable")
			return
		}
		limit, ok := scamLimitParam(r)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_limit", "limit must be 1..500")
			return
		}
		res, err := deps.Runner.Sweep(r.Context(), limit)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/moderation/scam-guarantee/sweep: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "scam_guarantee_sweep_failed", "scam guarantee sweep failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "listings_scanned": res.ListingsScanned, "cases_created": res.CasesCreated,
			"cases_processed": res.CasesProcessed, "refunded": res.Refunded, "queued": res.Queued,
			"no_payment": res.NoPayment, "revoked": res.Revoked, "manual_required": res.ManualRequired,
			"failed": res.Failed, "covered": res.Covered, "failures": res.Failures,
		})
	}
}

// ScamGuaranteeMetricsRunner reads recorded guarantee metrics.
// *scamguarantee.Service implements it.
type ScamGuaranteeMetricsRunner interface {
	Metrics(ctx context.Context, since time.Time) (scamguarantee.Metrics, error)
}

// ScamGuaranteeMetricsDeps bundles GET /_admin/moderation/scam-guarantee/metrics.
type ScamGuaranteeMetricsDeps struct {
	Runner ScamGuaranteeMetricsRunner
	Now    func() time.Time
}

// ScamGuaranteeMetricsHandler serves
// GET /_admin/moderation/scam-guarantee/metrics?days=30.
func ScamGuaranteeMetricsHandler(deps ScamGuaranteeMetricsDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "scam guarantee metrics unavailable")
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
		m, err := deps.Runner.Metrics(r.Context(), now().UTC().Add(-time.Duration(days)*24*time.Hour))
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/moderation/scam-guarantee/metrics: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "scam_guarantee_metrics_failed", "scam guarantee metrics failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m)
	}
}

// ScamGuaranteeCaseLister lists guarantee cases for admin visibility.
// *scamguarantee.Service implements it.
type ScamGuaranteeCaseLister interface {
	ListCases(ctx context.Context, f scamguarantee.CaseFilter) ([]scamguarantee.Case, error)
}

// ScamGuaranteeCasesDeps bundles GET /_admin/moderation/scam-guarantee/cases.
type ScamGuaranteeCasesDeps struct {
	Lister ScamGuaranteeCaseLister
}

// ScamGuaranteeCasesHandler serves
// GET /_admin/moderation/scam-guarantee/cases?status=&slug=&limit=100.
func ScamGuaranteeCasesHandler(deps ScamGuaranteeCasesDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Lister == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "scam guarantee cases unavailable")
			return
		}
		q := r.URL.Query()
		limit := 100
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > scamguarantee.MaxSweepLimit {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_limit", "limit must be 1..500")
				return
			}
			limit = n
		}
		status := strings.TrimSpace(q.Get("status"))
		if status != "" {
			switch status {
			case scamguarantee.StatusPending, scamguarantee.StatusRefundQueued, scamguarantee.StatusRefunded,
				scamguarantee.StatusNoPayment, scamguarantee.StatusRevoked, scamguarantee.StatusManualRequired,
				scamguarantee.StatusRefundFailed, scamguarantee.StatusCovered:
			default:
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_status", "unknown guarantee case status")
				return
			}
		}
		cases, err := deps.Lister.ListCases(r.Context(), scamguarantee.CaseFilter{
			Status: status, Slug: strings.TrimSpace(q.Get("slug")), Limit: limit,
		})
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/moderation/scam-guarantee/cases: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "scam_guarantee_cases_failed", "could not list guarantee cases")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"cases": cases, "count": len(cases), "limit": limit})
	}
}
