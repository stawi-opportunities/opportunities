//go:build integration

package matching_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// The summary a free seeker's dashboard shows: how many current matches on
// live listings background matching found, and how many of them are strong
// (at or above the alert floor). Alerted matches still count (the free
// teaser named one); dismissed, overflow, retired, closed and hidden ones,
// and other seekers' matches, do not.
func TestStore_MatchSummary(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	const cand = "cand-summary"
	for _, id := range []string{"s95", "s90", "s75", "sdismissed", "soverflow", "sclosed", "shidden", "sother",
		"sretired", "sexpired", "sstale", "srerank"} {
		seedShortlistOpp(t, ctx, db, id, id == "shidden")
	}
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET status = 'closed' WHERE canonical_id = 'sclosed'`)
	require.NoError(t, err)
	seedShortlistMatch(t, ctx, db, cand, "s95", "new", 0.95, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "s90", "new", 0.90, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "s75", "new", 0.75, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "sdismissed", "dismissed", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "soverflow", "overflow", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "sclosed", "new", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "shidden", "new", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, "someone-else", "sother", "new", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "sretired", "retired", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "sexpired", "new", 0.99, nil, base)
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET deadline = now() - interval '1 day' WHERE canonical_id = 'sexpired'`)
	require.NoError(t, err)
	// Strong on the raw fit but below the floor once reranked: not a shortlist match.
	seedShortlistMatch(t, ctx, db, cand, "srerank", "new", 0.95, nil, base)
	_, err = db.ExecContext(ctx, `UPDATE candidate_matches SET rerank_score = 0.5 WHERE opportunity_id = 'srerank'`)
	require.NoError(t, err)
	// Made before the profile's latest embedding (an old job title): not current.
	seedShortlistMatch(t, ctx, db, cand, "sstale", "new", 0.99, nil, base.Add(-2*time.Hour))
	_, err = db.ExecContext(ctx, `UPDATE candidate_matches SET last_matched_at = $2 WHERE opportunity_id = 'sstale' AND candidate_id = $1`,
		cand, base.Add(-2*time.Hour))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_match_indexes (candidate_id, embedding, embedded_at)
		VALUES ($1, array_fill(0.01, ARRAY[1024])::vector, $2)
		ON CONFLICT (candidate_id) DO UPDATE SET embedded_at = EXCLUDED.embedded_at`, cand, base.Add(-time.Hour-time.Minute))
	require.NoError(t, err)

	// The teaser already named s95: it still counts.
	_, err = s.ClaimAlertMatches(ctx, cand, []string{"s95"}, 0.85, 1)
	require.NoError(t, err)

	got, err := s.MatchSummary(ctx, cand, 0.70, 0.85)
	require.NoError(t, err)
	require.Equal(t, matching.MatchSummary{Matches: 3, Strong: 2}, got)

	// An alert floor set below the shortlist floor never counts a non-match as strong.
	low, err := s.MatchSummary(ctx, cand, 0.80, 0.50)
	require.NoError(t, err)
	require.Equal(t, matching.MatchSummary{Matches: 2, Strong: 2}, low)

	empty, err := s.MatchSummary(ctx, "nobody", 0.70, 0.85)
	require.NoError(t, err)
	require.Equal(t, matching.MatchSummary{}, empty)
}
