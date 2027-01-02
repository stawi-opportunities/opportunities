package v1

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

// MatchAlertSweepRunner runs one bounded match-alert outbox pass.
// *alerts.Dispatcher implements it.
type MatchAlertSweepRunner interface {
	Sweep(ctx context.Context, limit int) (alerts.SweepSummary, error)
}

// MatchAlertSweepDeps bundles POST /_admin/matches/alerts/sweep.
type MatchAlertSweepDeps struct {
	Runner MatchAlertSweepRunner
	// Limit caps due alerts delivered per pass (default alerts.SweepDefaultLimit).
	Limit int
}

type matchAlertSweepResponse struct {
	OK                     bool  `json:"ok"`
	Sent                   int   `json:"sent"`
	ExpiredRecommendations int64 `json:"expired_recommendations"`
	RetentionDeleted       int64 `json:"retention_deleted"`
}

// MatchAlertSweepHandler serves POST /_admin/matches/alerts/sweep
// (definitions/trustage/matches-alert-outbox-sweep.json, every minute).
// One bounded pass expires closed pending recommendations, delivers due
// queued alerts and deletes settled outbox rows past retention. Overlapping
// Trustage runs are safe through the outbox leases and dedupe keys; a failed
// pass answers 502 so Trustage retries.
func MatchAlertSweepHandler(deps MatchAlertSweepDeps) http.HandlerFunc {
	limit := deps.Limit
	if limit <= 0 {
		limit = alerts.SweepDefaultLimit
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "match alert sweep unavailable")
			return
		}
		sum, err := deps.Runner.Sweep(r.Context(), limit)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/matches/alerts/sweep: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "match_alert_sweep_failed", "match alert sweep pass failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(matchAlertSweepResponse{
			OK: true, Sent: sum.Sent, ExpiredRecommendations: sum.ExpiredRecommendations,
			RetentionDeleted: sum.RetentionDeleted,
		})
	}
}

// PlacementReembedSweepRunner runs one bounded placement re-embed outbox pass.
// *placement.ReembedWorker implements it.
type PlacementReembedSweepRunner interface {
	Sweep(ctx context.Context, limit int) (placement.ReembedSummary, error)
}

// PlacementReembedSweepDeps bundles POST /_admin/candidates/placement-reembed/sweep.
type PlacementReembedSweepDeps struct {
	Runner PlacementReembedSweepRunner
	// Limit caps queued candidates processed per pass (default
	// placement.ReembedBatchLimit).
	Limit int
}

type placementReembedSweepResponse struct {
	OK               bool  `json:"ok"`
	Drained          int   `json:"drained"`
	RetentionDeleted int64 `json:"retention_deleted"`
}

// PlacementReembedSweepHandler serves
// POST /_admin/candidates/placement-reembed/sweep
// (definitions/trustage/candidates-placement-reembed-sweep.json, every
// minute). One bounded pass drains queued persona re-embeds and deletes
// settled rows past retention. Overlapping runs are safe through the outbox
// leases; a failed pass answers 502 so Trustage retries.
func PlacementReembedSweepHandler(deps PlacementReembedSweepDeps) http.HandlerFunc {
	limit := deps.Limit
	if limit <= 0 {
		limit = placement.ReembedBatchLimit
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "placement reembed sweep unavailable")
			return
		}
		sum, err := deps.Runner.Sweep(r.Context(), limit)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/candidates/placement-reembed/sweep: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "placement_reembed_sweep_failed", "placement reembed sweep pass failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(placementReembedSweepResponse{
			OK: true, Drained: sum.Drained, RetentionDeleted: sum.RetentionDeleted,
		})
	}
}

// CVStructureReaperRunner runs one bounded CV structure reaper pass.
// cvupload.ReaperRunner implements it.
type CVStructureReaperRunner interface {
	RunOnce(ctx context.Context) (cvupload.ReaperSummary, error)
}

// CVStructureReaperDeps bundles POST /_admin/cv/structure/reap.
type CVStructureReaperDeps struct {
	Runner CVStructureReaperRunner
}

type cvStructureReaperResponse struct {
	OK     bool  `json:"ok"`
	Failed int64 `json:"failed"`
	Purged int64 `json:"purged"`
}

// CVStructureReaperHandler serves POST /_admin/cv/structure/reap
// (definitions/trustage/candidates-cv-structure-reaper.json, every five
// minutes). One bounded pass fails stale sectioning jobs and deletes finished
// jobs/attempts past retention. A failed pass answers 502 so Trustage retries.
func CVStructureReaperHandler(deps CVStructureReaperDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "cv structure reaper unavailable")
			return
		}
		sum, err := deps.Runner.RunOnce(r.Context())
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/cv/structure/reap: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "cv_structure_reap_failed", "cv structure reaper pass failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cvStructureReaperResponse{
			OK: true, Failed: sum.Failed, Purged: sum.Purged,
		})
	}
}

// CandidateReembedSweepRunner runs one bounded candidate re-embed pass.
// *matchingv1.CandidateReembedder implements it.
type CandidateReembedSweepRunner interface {
	Step(ctx context.Context) (int, error)
}

// CandidateReembedSweepDeps bundles POST /_admin/candidates/reembed/sweep.
type CandidateReembedSweepDeps struct {
	Runner CandidateReembedSweepRunner
}

type candidateReembedSweepResponse struct {
	OK      bool `json:"ok"`
	Rebuilt int  `json:"rebuilt"`
}

// CandidateReembedSweepHandler serves POST /_admin/candidates/reembed/sweep
// (definitions/trustage/candidates-reembed-sweep.json, every minute). One
// bounded pass rebuilds stale seeker vectors in the current format; persona
// owned vectors are queued for the persona rebuild. Overlapping runs claim
// disjoint leased rows; a failed pass answers 502 so Trustage retries.
func CandidateReembedSweepHandler(deps CandidateReembedSweepDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "candidate reembed sweep unavailable")
			return
		}
		rebuilt, err := deps.Runner.Step(r.Context())
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/candidates/reembed/sweep: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_reembed_sweep_failed", "candidate reembed sweep pass failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(candidateReembedSweepResponse{OK: true, Rebuilt: rebuilt})
	}
}
