//go:build integration

package matching_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// The alert floor: an unset or out-of-range setting is the calibrated
// default, a usable one is taken as is.
func TestAlertFloor(t *testing.T) {
	for _, tc := range []struct {
		in, want float64
	}{
		{0, matching.DefaultAlertMinScore},
		{-1, matching.DefaultAlertMinScore},
		{1.5, matching.DefaultAlertMinScore},
		{0.9, 0.9},
		{1, 1},
	} {
		require.InDelta(t, tc.want, matching.AlertFloor(tc.in), 1e-9, "in=%v", tc.in)
	}
}

func oppIDs(ms []matching.DigestMatch) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.OpportunityID)
	}
	return out
}

// A claim takes the best unalerted matches at or above the floor, up to the
// limit, on live listings only; a match is claimed once, whoever asks, and a
// released claim can be taken again.
func TestStore_ClaimAlertMatches(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	cand := "cand-alert"
	for _, id := range []string{"a95", "a90", "a88", "a80", "adismissed", "aoverflow", "aclosed"} {
		seedShortlistOpp(t, ctx, db, id, false)
	}
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET status = 'closed' WHERE canonical_id = 'aclosed'`)
	require.NoError(t, err)
	seedShortlistMatch(t, ctx, db, cand, "a95", "new", 0.95, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "a90", "new", 0.90, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "a88", "new", 0.88, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "a80", "new", 0.80, nil, base) // below the floor
	seedShortlistMatch(t, ctx, db, cand, "adismissed", "dismissed", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "aoverflow", "overflow", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "aclosed", "new", 0.99, nil, base)
	all := []string{"a80", "a88", "a90", "a95", "adismissed", "aoverflow", "aclosed", "not-a-match"}

	got, err := s.ClaimAlertMatches(ctx, cand, all, 0.85, 2)
	require.NoError(t, err)
	require.Equal(t, []string{"a95", "a90"}, oppIDs(got), "the best two above the floor, best first")

	got, err = s.ClaimAlertMatches(ctx, cand, all, 0.85, 2)
	require.NoError(t, err)
	require.Equal(t, []string{"a88"}, oppIDs(got), "never the ones already alerted")

	got, err = s.ClaimAlertMatches(ctx, cand, all, 0.85, 2)
	require.NoError(t, err)
	require.Empty(t, oppIDs(got), "nothing qualifying is left")

	require.NoError(t, s.ReleaseAlertMatches(ctx, cand, []string{"a88"}))
	got, err = s.ClaimAlertMatches(ctx, cand, all, 0.85, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"a88"}, oppIDs(got), "a released claim (failed send) is taken again")

	// The digest never lists an alerted match.
	digest, err := s.ListTopUnseenMatchesForDigest(ctx, cand, matching.AlertReceiptChannel, 0.85, 2)
	require.NoError(t, err)
	require.Empty(t, digest)
}

// Concurrent alerts for the same match (fan-out redelivery, a manual match
// and the digest at once) claim it exactly once.
func TestStore_ClaimAlertMatches_OnceUnderConcurrency(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	seedShortlistOpp(t, ctx, db, "race", false)
	seedShortlistMatch(t, ctx, db, "cand-race", "race", "new", 0.95, nil, time.Now().UTC())

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins int
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := s.ClaimAlertMatches(ctx, "cand-race", []string{"race"}, 0.85, 2)
			if err != nil {
				t.Errorf("claim: %v", err)
				return
			}
			mu.Lock()
			wins += len(got)
			mu.Unlock()
		}()
	}
	wg.Wait()
	require.Equal(t, 1, wins)
}

// The digest lists only unalerted matches at or above the alert floor, best
// first, capped at the limit.
func TestStore_ListTopUnseenMatchesForDigest_FloorAndCap(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	cand := "cand-dig"
	for _, id := range []string{"d97", "d93", "d91", "d70"} {
		seedShortlistOpp(t, ctx, db, id, false)
	}
	seedShortlistMatch(t, ctx, db, cand, "d97", "new", 0.97, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "d93", "new", 0.93, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "d91", "new", 0.91, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "d70", "new", 0.70, nil, base)

	got, err := s.ListTopUnseenMatchesForDigest(ctx, cand, matching.AlertReceiptChannel, 0.85, 2)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "d97", got[0].OpportunityID)
	require.Equal(t, "d93", got[1].OpportunityID)

	claimed, err := s.ClaimAlertMatches(ctx, cand, []string{"d97"}, 0.85, 2)
	require.NoError(t, err)
	require.Equal(t, []string{"d97"}, oppIDs(claimed))
	got, err = s.ListTopUnseenMatchesForDigest(ctx, cand, matching.AlertReceiptChannel, 0.85, 2)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "d93", got[0].OpportunityID)
	require.Equal(t, "d91", got[1].OpportunityID, "the 0.70 match never qualifies")
}

// The free upsell counts the candidate's other strong matches on live
// listings: at or above the floor, not dismissed, overflowed or retired,
// without the ones the alert names.
func TestStore_CountStrongMatches(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	cand := "cand-count"
	for _, id := range []string{"c1", "c2", "c3", "cweak", "cdis", "chidden"} {
		seedShortlistOpp(t, ctx, db, id, id == "chidden")
	}
	seedShortlistMatch(t, ctx, db, cand, "c1", "new", 0.95, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "c2", "viewed", 0.90, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "c3", "new", 0.86, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "cweak", "new", 0.80, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "cdis", "dismissed", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "chidden", "new", 0.99, nil, base)
	seedShortlistMatch(t, ctx, db, "someone-else", "c1", "new", 0.99, nil, base)

	n, err := s.CountStrongMatches(ctx, cand, 0.85, []string{"c1"})
	require.NoError(t, err)
	require.Equal(t, 2, n)
	n, err = s.CountStrongMatches(ctx, cand, 0.85, nil)
	require.NoError(t, err)
	require.Equal(t, 3, n)
}

// A free teaser claims the best unalerted strong match found by foundBefore,
// leaving out the skipped (not-for-me) listings, once.
func TestStore_ClaimTeaserMatch(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	now := time.Now().UTC()
	cand := "cand-teaser"
	for _, id := range []string{"t99", "t95", "t92", "t80"} {
		seedShortlistOpp(t, ctx, db, id, false)
	}
	seedShortlistMatch(t, ctx, db, cand, "t99", "new", 0.99, nil, now.Add(time.Hour)) // found after the cut
	seedShortlistMatch(t, ctx, db, cand, "t95", "new", 0.95, nil, now.Add(-time.Hour))
	seedShortlistMatch(t, ctx, db, cand, "t92", "new", 0.92, nil, now.Add(-time.Hour))
	seedShortlistMatch(t, ctx, db, cand, "t80", "new", 0.80, nil, now.Add(-time.Hour))

	m, ok, err := s.ClaimTeaserMatch(ctx, cand, 0.85, now, []string{"t95"})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "t92", m.OpportunityID, "the best one found by the cut, not skipped")
	require.Equal(t, "Role t92", m.Title)
	require.Equal(t, "t92", m.Slug)

	m, ok, err = s.ClaimTeaserMatch(ctx, cand, 0.85, now, nil)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "t95", m.OpportunityID)

	_, ok, err = s.ClaimTeaserMatch(ctx, cand, 0.85, now, nil)
	require.NoError(t, err)
	require.False(t, ok, "t80 is weak and t99 was found after the cut")
}

// A match an alert already named is not among the "more" a teaser counts.
func TestStore_CountStrongMatches_LeavesOutAlerted(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	for _, id := range []string{"k1", "k2"} {
		seedShortlistOpp(t, ctx, db, id, false)
		seedShortlistMatch(t, ctx, db, "cand-k", id, "new", 0.95, nil, base)
	}
	_, err := s.ClaimAlertMatches(ctx, "cand-k", []string{"k1"}, 0.85, 1)
	require.NoError(t, err)
	n, err := s.CountStrongMatches(ctx, "cand-k", 0.85, nil)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}
