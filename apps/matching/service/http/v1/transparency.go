package v1

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/transparency"
)

// TransparencyReader reads the latest published transparency snapshot.
// *transparency.Service implements it.
type TransparencyReader interface {
	Latest(ctx context.Context) (transparency.Snapshot, bool, error)
}

// TransparencyDeps bundles GET /transparency.
type TransparencyDeps struct {
	Reader TransparencyReader
}

// TransparencyHandler serves GET /transparency, the public read endpoint.
// It returns only the latest stored (already suppressed) snapshot, or
// {"published":false} when no daily snapshot has been produced yet. It never
// reads raw ledger rows or exposes candidate, application or employer data.
func TransparencyHandler(deps TransparencyDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Reader == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "transparency snapshot unavailable")
			return
		}
		snap, found, err := deps.Reader.Latest(r.Context())
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("GET /transparency: latest snapshot failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "transparency_unavailable", "could not load transparency snapshot")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		if !found {
			_ = json.NewEncoder(w).Encode(transparency.Response{Published: false})
			return
		}
		_ = json.NewEncoder(w).Encode(transparency.Response{Published: true, Snapshot: &snap})
	}
}
