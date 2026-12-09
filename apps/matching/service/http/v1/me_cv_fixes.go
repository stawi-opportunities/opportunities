package v1

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvfixes"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// cvFixesResponse is the GET /me/cv/fixes body.
type cvFixesResponse struct {
	Present     bool                   `json:"present"`
	Pending     bool                   `json:"pending"`
	Paid        bool                   `json:"paid"`
	CVVersion   int                    `json:"cv_version"`
	Total       int                    `json:"total"`
	LockedCount int                    `json:"locked_count"`
	Fixes       []candidatestore.CVFix `json:"fixes"`
}

// MeCVFixesHandler serves GET /me/cv/fixes: the signed-in seeker's latest
// CV fixes. A seeker without an active plan gets the first fix in full and
// only the count of the rest; the locked fixes never leave the server.
func MeCVFixesHandler(svc *cvfixes.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		v, err := svc.For(ctx, profileID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/cv/fixes: read failed")
			if errors.Is(err, cvfixes.ErrTierLookup) {
				httpmw.ProblemJSON(w, http.StatusBadGateway, "tier_lookup_failed", "could not load your plan")
				return
			}
			httpmw.ProblemJSON(w, http.StatusBadGateway, "cv_fixes_read_failed", "could not load your CV fixes")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		_ = json.NewEncoder(w).Encode(cvFixesResponse{
			Present:     v.Present,
			Pending:     v.Pending,
			Paid:        v.Paid,
			CVVersion:   v.CVVersion,
			Total:       v.Total,
			LockedCount: v.LockedCount,
			Fixes:       v.Fixes,
		})
	}
}
