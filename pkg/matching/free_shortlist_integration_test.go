//go:build integration

package matching_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func seedShortlistOpp(t *testing.T, ctx context.Context, db *sql.DB, id string, hidden bool) {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
		VALUES ($1::text, $1::text, 'job', 'Role '||$1::text, 'https://x.test/'||$1::text, 'active', $2)`, id, hidden)
	require.NoError(t, err)
}

func seedShortlistMatch(t *testing.T, ctx context.Context, db *sql.DB, cand, opp, status string, score float64, rerank *float64, created time.Time) {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score, rerank_score, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, "m-"+cand+"-"+opp, cand, opp, status, score, rerank, created)
	require.NoError(t, err)
}

// The free shortlist is the candidate's top matches by effective score
// (rerank first), above the 0.70 floor, among live listings. A dismissed
// match keeps its slot, so dismissing never reveals a locked match; overflow
// rows, hidden listings and weak matches take no slot. The locked count is
// the rest of the active matches, capped at the preview size.
func TestStore_FreeShortlist(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	f := func(v float64) *float64 { return &v }

	for i := 1; i <= 12; i++ {
		seedShortlistOpp(t, ctx, db, fmt.Sprintf("o%02d", i), false)
	}
	seedShortlistOpp(t, ctx, db, "ohidden", true)
	cand := "cand-free"
	// Effective scores: o01 0.99 (rerank), o02 0.95 dismissed, o03 0.93, o04 0.91 ...
	seedShortlistMatch(t, ctx, db, cand, "o01", "new", 0.71, f(0.99), base)
	seedShortlistMatch(t, ctx, db, cand, "o02", "dismissed", 0.95, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "ohidden", "new", 0.98, nil, base)  // hidden listing: no slot
	seedShortlistMatch(t, ctx, db, cand, "o12", "overflow", 0.97, nil, base) // overflow: no slot
	seedShortlistMatch(t, ctx, db, cand, "o11", "new", 0.65, nil, base)      // below the floor
	for i := 3; i <= 10; i++ {
		seedShortlistMatch(t, ctx, db, cand, fmt.Sprintf("o%02d", i), "new", 0.95-float64(i)*0.01, nil, base)
	}
	// Another candidate's matches never count.
	seedShortlistMatch(t, ctx, db, "cand-other", "o05", "new", 0.99, nil, base)

	got, err := s.FreeShortlist(ctx, cand, 3, 6, 0)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"o01", "o02", "o03"}, got.Unlocked, "the dismissed o02 keeps its slot")
	require.Equal(t, 6, got.LockedCount, "o04..o10 are 7 locked matches, capped at the preview of 6")
	require.True(t, got.Allows("o03"))
	require.False(t, got.Allows("o04"))

	got, err = s.FreeShortlist(ctx, cand, 3, 20, 0)
	require.NoError(t, err)
	require.Equal(t, 7, got.LockedCount)

	got, err = s.FreeShortlist(ctx, "cand-none", 3, 6, 0)
	require.NoError(t, err)
	require.Empty(t, got.Unlocked)
	require.Zero(t, got.LockedCount)
}

func seedShortlistIndex(t *testing.T, ctx context.Context, db *sql.DB, cand string) {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_match_indexes (candidate_id, embedding)
		VALUES ($1, array_fill(0.1::real, ARRAY[1024])::vector)`, cand)
	require.NoError(t, err)
}

// Rows carry what the free tier shows, best first; the floor comes from
// the caller (MATCHING_MIN_SCORE) and applies to rows and count alike.
func TestStore_FreeShortlist_RowsAndConfiguredFloor(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	for i := 1; i <= 5; i++ {
		seedShortlistOpp(t, ctx, db, fmt.Sprintf("r%02d", i), false)
	}
	cand := "prof_floor" // matches are keyed by the profile id
	for i, score := range []float64{0.80, 0.60, 0.50, 0.46, 0.40} {
		seedShortlistMatch(t, ctx, db, cand, fmt.Sprintf("r%02d", i+1), "new", score, nil, base)
	}

	got, err := s.FreeShortlist(ctx, cand, 3, 6, 0.45)
	require.NoError(t, err)
	require.Equal(t, 0.45, got.MinScore)
	require.Equal(t, []string{"r01", "r02", "r03"}, got.Unlocked)
	require.Len(t, got.Rows, 3)
	require.Equal(t, "Role r01", got.Rows[0].Title)
	require.Equal(t, "https://x.test/r01", got.Rows[0].ApplyURL)
	require.InDelta(t, 0.80, got.Rows[0].Score, 1e-9)
	require.Equal(t, 1, got.LockedCount, "r04 (0.46) is locked; r05 (0.40) is below the floor")

	got, err = s.FreeShortlist(ctx, cand, 3, 6, 0) // unset: default floor
	require.NoError(t, err)
	require.Equal(t, matching.DefaultFreeShortlistMinScore, got.MinScore)
	require.Equal(t, []string{"r01"}, got.Unlocked)
	require.Zero(t, got.LockedCount)
}

// A listing whose deadline has passed takes no slot.
func TestStore_FreeShortlist_ExcludesExpiredListings(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	for _, id := range []string{"e_live", "e_expired", "e_future", "e_live2"} {
		seedShortlistOpp(t, ctx, db, id, false)
	}
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET deadline = now() - interval '1 day' WHERE canonical_id = 'e_expired'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET deadline = now() + interval '1 day' WHERE canonical_id = 'e_future'`)
	require.NoError(t, err)
	cand := "prof_deadline"
	seedShortlistMatch(t, ctx, db, cand, "e_expired", "new", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "e_future", "new", 0.90, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "e_live", "new", 0.85, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "e_live2", "new", 0.80, nil, base)

	got, err := s.FreeShortlist(ctx, cand, 3, 6, 0.70)
	require.NoError(t, err)
	require.Equal(t, []string{"e_future", "e_live", "e_live2"}, got.Unlocked)
	require.Zero(t, got.LockedCount)
}

// After a new CV (the embedding changes), matches only the old CV produced
// no longer hold the free slots, however high they scored; matches the new
// profile finds — new pairs or old pairs it hits again — do.
func TestStore_FreeShortlist_StaleMatchesFromOldCVDoNotHideNewOnes(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	idx := matching.NewIndexStore(db)
	cand := "prof_newcv"
	for i := 1; i <= 6; i++ {
		seedShortlistOpp(t, ctx, db, fmt.Sprintf("c%02d", i), false)
	}
	vec := func(v float32) []float32 {
		out := make([]float32, 1024)
		out[0] = v
		return out
	}
	upsert := func(opp string, score float64) {
		t.Helper()
		require.NoError(t, s.UpsertMatches(ctx, []matching.Match{{
			MatchID: "m-" + opp + fmt.Sprint(time.Now().UnixNano()), CandidateID: cand, OpportunityID: opp,
			Status: matching.StatusNew, Score: score,
		}}))
	}

	// Old CV: three strong matches.
	require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{CandidateID: cand, Embedding: vec(1), Kinds: []string{"job"}, Enabled: true}))
	upsert("c01", 0.99)
	upsert("c02", 0.98)
	upsert("c03", 0.97)
	got, err := s.FreeShortlist(ctx, cand, 3, 6, 0.70)
	require.NoError(t, err)
	require.Equal(t, []string{"c01", "c02", "c03"}, got.Unlocked, "first CV: every match counts")

	// New CV: the embedding changes; the new profile finds c04, c05 and
	// hits c03 again (with a lower score, which does not lower the row).
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{CandidateID: cand, Embedding: vec(2), Kinds: []string{"job"}, Enabled: true}))
	upsert("c04", 0.80)
	upsert("c05", 0.75)
	upsert("c03", 0.72)
	got, err = s.FreeShortlist(ctx, cand, 3, 6, 0.70)
	require.NoError(t, err)
	require.Equal(t, []string{"c03", "c04", "c05"}, got.Unlocked)
	require.Zero(t, got.LockedCount, "c01, c02 belong to the old CV and are not counted")

	// Re-saving the same embedding (no profile change) keeps the scope.
	require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{CandidateID: cand, Embedding: vec(2), Kinds: []string{"job"}, Enabled: true}))
	got, err = s.FreeShortlist(ctx, cand, 3, 6, 0.70)
	require.NoError(t, err)
	require.Equal(t, []string{"c03", "c04", "c05"}, got.Unlocked)

	// The upsert stays score-monotonic: c03 keeps 0.97.
	m, err := s.GetByPair(ctx, cand, "c03")
	require.NoError(t, err)
	require.InDelta(t, 0.97, m.Score, 1e-9)
}

// Changing preferences (index filters) also starts a new scope.
func TestStore_FreeShortlist_PreferenceChangeStartsNewScope(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	idx := matching.NewIndexStore(db)
	cand := "prof_prefs"
	seedShortlistOpp(t, ctx, db, "p01", false)
	seedShortlistIndex(t, ctx, db, cand)
	seedShortlistMatch(t, ctx, db, cand, "p01", "new", 0.9, nil, time.Now().UTC().Add(-time.Hour))
	_, err := db.ExecContext(ctx, `UPDATE candidate_matches SET last_matched_at = now() - interval '1 hour' WHERE candidate_id = $1`, cand)
	require.NoError(t, err)

	require.NoError(t, idx.UpsertFilters(ctx, cand, matching.IndexFilters{Kinds: []string{"job"}}))
	got, err := s.FreeShortlist(ctx, cand, 3, 6, 0.70)
	require.NoError(t, err)
	require.Equal(t, []string{"p01"}, got.Unlocked, "same filters: no change")

	require.NoError(t, idx.UpsertFilters(ctx, cand, matching.IndexFilters{Kinds: []string{"job"}, Countries: []string{"KE"}}))
	got, err = s.FreeShortlist(ctx, cand, 3, 6, 0.70)
	require.NoError(t, err)
	require.Empty(t, got.Unlocked, "new preferences: the old match is out of scope until found again")
}
