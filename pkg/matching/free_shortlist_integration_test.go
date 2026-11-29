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

	got, err := s.FreeShortlist(ctx, cand, 3, 6)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"o01", "o02", "o03"}, got.Unlocked, "the dismissed o02 keeps its slot")
	require.Equal(t, 6, got.LockedCount, "o04..o10 are 7 locked matches, capped at the preview of 6")
	require.True(t, got.Allows("o03"))
	require.False(t, got.Allows("o04"))

	got, err = s.FreeShortlist(ctx, cand, 3, 20)
	require.NoError(t, err)
	require.Equal(t, 7, got.LockedCount)

	got, err = s.FreeShortlist(ctx, "cand-none", 3, 6)
	require.NoError(t, err)
	require.Empty(t, got.Unlocked)
	require.Zero(t, got.LockedCount)
}
