//go:build integration

package matching_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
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

// A job that closes after it was matched leaves the match list and every
// count of it; one the seeker saved or applied to stays in those lists,
// marked ended. A removed, held or duplicate listing is in no list.
func TestStore_JobsThatCloseAfterMatching(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	const cand = "cand-closes"
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err, q)
	}
	// Matched at the same moment with the same score, so only the id orders them.
	all := []string{"open-1", "open-2", "open-3", "open-mine", "past", "past-mine", "inactive-mine",
		"employer-mine", "gone-mine", "stopped-mine", "removed-mine", "held-mine", "dup-mine"}
	for _, id := range all {
		seedShortlistOpp(t, ctx, db, id, false)
		seedShortlistMatch(t, ctx, db, cand, id, "new", 0.9, nil, base)
		if strings.HasSuffix(id, "-mine") {
			exec(`INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id, created_at) VALUES ($1, $2, $3)`, cand, id, base)
			exec(`INSERT INTO applications (application_id, match_id, candidate_id, opportunity_id, status, metadata, submitted_at, created_at, updated_at)
				VALUES ('a-'||$2::text, 'm-'||$2::text, $1, $2::text, 'applied', '{}'::jsonb, $3, $3, $3)`, cand, id, base)
		}
	}
	// read pages through a list two at a time.
	read := func(f matching.FeedFilter) (ids, ended []string) {
		t.Helper()
		cursor := ""
		for {
			page, err := s.ListOpportunitiesForCandidate(ctx, matching.ListOpportunitiesParams{CandidateID: cand, Filter: f, Cursor: cursor, Limit: 2})
			require.NoError(t, err)
			for _, it := range page.Items {
				ids = append(ids, it.OpportunityID)
				if it.Ended {
					ended = append(ended, it.OpportunityID)
				}
			}
			if !page.HasMore {
				return ids, ended
			}
			require.Len(t, page.Items, 2, "every page but the last is full")
			cursor = page.NextCursor
		}
	}
	check := func(f matching.FeedFilter, want, wantEnded []string) {
		t.Helper()
		ids, ended := read(f)
		require.ElementsMatch(t, want, ids, "list %s", f)
		require.ElementsMatch(t, wantEnded, ended, "ended in %s", f)
	}
	matches := func() []string {
		t.Helper()
		var ids []string
		cursor := ""
		for {
			page, err := s.ListByCandidate(ctx, matching.ListByCandidateParams{CandidateID: cand, Limit: 2, Cursor: cursor})
			require.NoError(t, err)
			for _, m := range page.Items {
				ids = append(ids, m.OpportunityID)
			}
			if !page.HasMore {
				return ids
			}
			cursor = page.NextCursor
		}
	}
	check(matching.FilterMatches, all, nil)
	require.ElementsMatch(t, all, matches())

	exec(`UPDATE opportunities SET deadline = now() - interval '1 second' WHERE canonical_id LIKE 'past%'`)
	exec(`UPDATE opportunities SET deadline = date_trunc('day', now(), 'UTC') WHERE canonical_id = 'open-2'`)
	exec(`UPDATE opportunities SET status = 'expired' WHERE canonical_id = 'inactive-mine'`)
	for id, reason := range map[string]string{
		"employer-mine": domain.HiddenEmployerClosed, "gone-mine": domain.HiddenNotOnSource,
		"stopped-mine": "source stopped: paused", "removed-mine": "operator_removed",
		"held-mine": "held: new poster review", "dup-mine": "duplicate of open-1",
	} {
		exec(`UPDATE opportunities SET hidden = true, hidden_reason = $2 WHERE canonical_id = $1`, id, reason)
	}
	open := []string{"open-1", "open-2", "open-3", "open-mine"}
	ended := []string{"past-mine", "inactive-mine", "employer-mine", "gone-mine", "stopped-mine"}
	mine := append([]string{"open-mine"}, ended...)

	check(matching.FilterMatches, open, nil)
	check(matching.FilterStarred, mine, ended)
	check(matching.FilterApplied, mine, ended)
	check(matching.FilterAll, append(append([]string{}, open...), ended...), ended)
	require.ElementsMatch(t, open, matches())

	queued, _, err := s.SubscriptionSummary(ctx, cand, matching.ReadyFilter{})
	require.NoError(t, err)
	require.Equal(t, len(open), queued, "the dashboard count agrees with the list")
	sum, err := s.MatchSummary(ctx, cand, 0.7, 0.85)
	require.NoError(t, err)
	require.Equal(t, len(open), sum.Matches)
	top, err := s.ListTopMatchesForDigest(ctx, cand, 50)
	require.NoError(t, err)
	require.Len(t, top, len(open))

	// A match already acted on can still be read back.
	exec(`UPDATE candidate_matches SET status = 'applied' WHERE opportunity_id = 'past-mine'`)
	page, err := s.ListByCandidate(ctx, matching.ListByCandidateParams{CandidateID: cand, Statuses: []matching.MatchStatus{matching.StatusApplied}})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)

	// The last open listings close: nothing is listed, counted or "shown".
	exec(`UPDATE opportunities SET deadline = now() - interval '1 second' WHERE canonical_id LIKE 'open%'`)
	check(matching.FilterMatches, nil, nil)
	queued, _, err = s.SubscriptionSummary(ctx, cand, matching.ReadyFilter{})
	require.NoError(t, err)
	require.Zero(t, queued)
	shown, err := s.HasShownMatch(ctx, cand, 0, 0.7)
	require.NoError(t, err)
	require.False(t, shown, "the empty state agrees")
	check(matching.FilterApplied, mine, mine)
}
