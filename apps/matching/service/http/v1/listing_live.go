package v1

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// ListingLiveHandler answers GET /_internal/listings/live?id=<canonical_id>
// with {"live": bool}: whether the listing is on the public board now (not
// hidden by a moderator or a review hold, active, before its deadline).
// The ATS asks before taking an application to a free post, so a post
// waiting for review or removed by a moderator takes none.
func ListingLiveHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" || len(id) > 64 {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "id_required", "id is required")
			return
		}
		live, err := listingLive(r.Context(), db, id)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_internal/listings/live: read")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "read_failed", "could not read the listing")
			return
		}
		writeJSON(w, map[string]bool{"live": live})
	}
}

func listingLive(ctx context.Context, db *sql.DB, id string) (bool, error) {
	var live bool
	err := db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM opportunities
   WHERE canonical_id = $1 AND hidden = false AND status = 'active'
     AND `+domain.DeadlineOpenSQL("deadline")+`)`, id).Scan(&live)
	return live, err
}
