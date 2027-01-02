package v1

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/transparency"
)

// TransparencyRefresher computes, suppresses and persists one daily public
// transparency snapshot. *transparency.Service implements it.
type TransparencyRefresher interface {
	Refresh(ctx context.Context) (transparency.Snapshot, error)
}

// TransparencySnapshotDeps bundles POST /_admin/transparency/snapshot.
type TransparencySnapshotDeps struct {
	Refresher TransparencyRefresher
}

// TransparencySnapshotHandler serves POST /_admin/transparency/snapshot
// (Trustage, definitions/trustage/transparency-snapshot.json). One
// synchronous pass computes the daily aggregate from the outcome ledger,
// checkout ledger and moderation state, applies small-group suppression and
// upserts today's snapshot. The response is the published (already
// suppressed) snapshot, containing no individual-level data.
func TransparencySnapshotHandler(deps TransparencySnapshotDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Refresher == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "transparency snapshot unavailable")
			return
		}
		snap, err := deps.Refresher.Refresh(r.Context())
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/transparency/snapshot: refresh failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "transparency_refresh_failed", "could not refresh transparency snapshot")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(transparency.Response{Published: true, Snapshot: &snap})
	}
}
