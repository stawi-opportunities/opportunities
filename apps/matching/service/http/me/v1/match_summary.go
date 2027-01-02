package v1

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

type matchSummaryResp struct {
	// Paid is true for an entitled (active or trial) seeker.
	Paid bool `json:"paid"`
	// Matches is how many current matches background matching holds at or
	// above the shortlist floor; Strong how many reach the alert floor.
	Matches int `json:"matches"`
	Strong  int `json:"strong"`
}

// MatchSummaryHandler serves GET /me/matches/summary: how many matches and
// strong matches background matching holds for the seeker. A free seeker's
// dashboard shows these counts, never the jobs or their reasons, to say
// honestly what a subscription unlocks; for a free seeker both counts are
// capped at visibleMatches + lockedPreview so the endpoint never reveals a
// total beyond the preview. The matches themselves stay behind the free-tier
// gate of /me/opportunities.
func MatchSummaryHandler(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if d.DB == nil || d.Matches == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "matching_unavailable", "match pipeline not configured")
			return
		}
		profileID := httpmw.ProfileIDFromContext(ctx)
		matchKey, _, _, err := resolveMatchIdentity(ctx, d.DB, profileID)
		if errors.Is(err, sql.ErrNoRows) {
			httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "profile not found")
			return
		}
		if err != nil {
			util.Log(ctx).WithError(err).Warn("matches/summary: identity lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "profile_lookup_failed", "could not load your profile")
			return
		}
		paid, err := d.FreeTier.Paid(ctx, profileID)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadGateway, "tier_lookup_failed", "could not load your plan")
			return
		}
		sum, err := d.Matches.MatchSummary(ctx, matchKey, d.shortlistFloor(), d.AlertMinScore)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("matches/summary: count failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "summary_failed", "could not count your matches")
			return
		}
		if !paid {
			most := d.FreeTier.Lim().VisibleMatches + d.FreeTier.Lim().LockedPreview
			sum.Matches = min(sum.Matches, most)
			sum.Strong = min(sum.Strong, most)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		_ = json.NewEncoder(w).Encode(matchSummaryResp{Paid: paid, Matches: sum.Matches, Strong: sum.Strong})
	}
}
