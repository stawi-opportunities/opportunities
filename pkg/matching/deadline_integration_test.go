//go:build integration

package matching_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// Matches, digests and alerts use the site's deadline rule: a date-only
// deadline (midnight UTC) is open through that day, so its match is still
// shown and sent; one with a time of day is neither once it has passed.
func TestStore_DeadlineRule(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	const cand = "cand-deadline"
	ids := []string{"today", "yesterday", "timed"}
	for _, id := range ids {
		seedShortlistOpp(t, ctx, db, id, false)
		seedShortlistMatch(t, ctx, db, cand, id, "new", 0.95, nil, base)
	}
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET deadline = CASE canonical_id
		WHEN 'today' THEN date_trunc('day', now(), 'UTC')
		WHEN 'yesterday' THEN date_trunc('day', now(), 'UTC') - interval '1 day'
		WHEN 'timed' THEN now() - interval '1 second' END`)
	require.NoError(t, err)
	found := func(ms []matching.DigestMatch) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m.OpportunityID)
		}
		return out
	}

	sl, err := s.FreeShortlist(ctx, cand, 10, 10, 0.7)
	require.NoError(t, err)
	require.Equal(t, []string{"today"}, sl.Unlocked)

	for _, id := range ids {
		on, onErr := s.OnShortlist(ctx, cand, id, 10, 0.7)
		require.NoError(t, onErr)
		require.Equal(t, id == "today", on, "shortlist holds %s", id)
	}

	shown, err := s.HasShownMatch(ctx, cand, 10, 0.7)
	require.NoError(t, err)
	require.True(t, shown)

	sum, err := s.MatchSummary(ctx, cand, 0.7, 0.85)
	require.NoError(t, err)
	require.Equal(t, matching.MatchSummary{Matches: 1, Strong: 1}, sum)

	strong, err := s.CountStrongMatches(ctx, cand, 0.85, nil)
	require.NoError(t, err)
	require.Equal(t, 1, strong)

	digest, err := s.ListTopUnseenMatchesForDigest(ctx, cand, "email", 0.7, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"today"}, found(digest))

	teaser, ok, err := s.ClaimTeaserMatch(ctx, cand, 0.85, time.Now(), nil)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "today", teaser.OpportunityID)
	_, ok, err = s.ClaimTeaserMatch(ctx, cand, 0.85, time.Now(), nil)
	require.NoError(t, err)
	require.False(t, ok, "a closed listing is never the next teaser")

	_, err = db.ExecContext(ctx, `TRUNCATE match_notification_receipts`)
	require.NoError(t, err)
	claimed, err := s.ClaimAlertMatches(ctx, cand, ids, 0.85, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"today"}, found(claimed), "a closed listing is never claimed for an alert")
}

// A closed listing takes no recall slot: with room for one, the open listing
// is found although the closed ones are nearer.
func TestReverseKNN_ClosedListingsTakeNoRecallSlot(t *testing.T) {
	db, ctx := setupStoreDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, apply_url, status, hidden, embedding, deadline)
		SELECT id, id, 'job', 'Cook', 'https://x.test/'||id, 'active', false,
		       (ARRAY[1.0::real, off::real] || array_fill(0::real, ARRAY[1022]))::vector, deadline
		FROM (VALUES
			('today', 0.3, date_trunc('day', now(), 'UTC')),
			('yesterday', 0, date_trunc('day', now(), 'UTC') - interval '1 day'),
			('timed', 0.1, now() - interval '1 second')) v(id, off, deadline)`)
	require.NoError(t, err)
	vec := make([]float32, 1024)
	vec[0] = 1
	for _, limit := range []int{1, 10} {
		hits, err := matching.NewKNN(db).ReverseKNN(ctx, matching.ReverseKNNParams{CandidateEmbedding: vec, Limit: limit})
		require.NoError(t, err)
		require.Len(t, hits, 1)
		require.Equal(t, "today", hits[0].OpportunityID)
	}
}
