//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// GET /me/matches/summary: the counts a free seeker's dashboard shows (how
// many matches, how many strong) without the jobs themselves.
func TestMatchSummary(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	gate := &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)}
	deps := &v1.Deps{DB: db, Matches: matching.NewStore(db), FreeTier: gate, DefaultMinScore: 0.70, AlertMinScore: 0.85}
	h := httpmw.NewCandidateAuth(nil)(v1.MatchSummaryHandler(deps))

	seedProfile(t, db, ctx, "u_free", "free", "")
	seedProfile(t, db, ctx, "u_paid", "paid", "starter")
	scores := []float64{0.95, 0.88, 0.75, 0.74, 0.73, 0.72, 0.72, 0.72, 0.72, 0.72, 0.72}
	for i, score := range scores {
		id := "sum-" + string(rune('a'+i))
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
			VALUES ($1::text, $1::text, 'job', 'Cook', 'https://x.test', 'active')`, id)
		require.NoError(t, err)
		for _, cand := range []string{"u_free", "u_paid"} {
			_, err = db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
				VALUES ($1, $2, $3, 'new', $4)`, cand+id, cand, id, score)
			require.NoError(t, err)
		}
	}

	get := func(cand string) (int, map[string]any) {
		r := httptest.NewRequest(http.MethodGet, "/me/matches/summary", nil)
		if cand != "" {
			r.Header.Set("X-Candidate-ID", cand)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	limits := freetier.Default()
	most := limits.VisibleMatches + limits.LockedPreview
	tests := []struct {
		name string
		cand string
		code int
		want map[string]any
	}{
		{"free: counts capped at visible plus locked preview", "u_free", http.StatusOK,
			map[string]any{"paid": false, "matches": float64(most), "strong": 2.0}},
		{"paid: exact counts", "u_paid", http.StatusOK,
			map[string]any{"paid": true, "matches": float64(len(scores)), "strong": 2.0}},
		{"no profile", "u_nobody", http.StatusNotFound, nil},
		{"signed out", "", http.StatusUnauthorized, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out := get(tc.cand)
			require.Equal(t, tc.code, code)
			if tc.want != nil {
				require.Equal(t, tc.want, out)
			}
		})
	}
}
