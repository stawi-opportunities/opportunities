//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// No paywall leak: on the free plan, marking unlocked matches "not for me"
// and undoing it never puts a locked match's title, company or apply link
// in front of the seeker, and the locked count stays as it was.
// Runs as the RLS-bound runtime role, through the real feed handler.
func TestFreeFeed_NotForMeNeverRevealsALockedMatch(t *testing.T) {
	ctx := context.Background()
	owner, app := testhelpers.PostgresWithAppRole(t, ctx)
	limits := freetier.Default()
	limits.VisibleMatches = 3 // a free shortlist configured: its paywall must not leak
	require.Positive(t, limits.VisibleMatches)
	n := limits.VisibleMatches + 3
	_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription) VALUES ('cp1', 'c1', 'free')`)
	require.NoError(t, err)
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("o%02d", i)
		_, err := owner.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, issuing_entity, apply_url, status, hidden)
			VALUES ($1::varchar(20), $1::text, 'job', 'Title-'||$1::text, 'Company-'||$1::text, 'https://apply.test/'||$1::text, 'active', false)`, id)
		require.NoError(t, err)
		_, err = owner.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
			VALUES ('m-'||$1::text, 'c1', $1::text, 'new', $2)`, id, 0.95-float64(i)*0.01)
		require.NoError(t, err)
	}
	store := matching.NewStore(app)
	gate := &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: app}, Shortlist: store, MinScore: 0.70}
	h := httpmw.NewCandidateAuth(nil)(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: store, FreeTier: gate}))
	fs := matching.NewFeedbackStore(app)

	type page struct {
		Items []struct {
			OpportunityID string `json:"opportunity_id"`
		} `json:"items"`
		LockedCount *int `json:"locked_count"`
	}
	feed := func(filter string) (page, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/me/opportunities?filter="+filter, nil)
		req.Header.Set("X-Candidate-ID", "c1")
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var p page
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
		return p, rec.Body.String()
	}
	locked := func() []string {
		var out []string
		for i := limits.VisibleMatches + 1; i <= n; i++ {
			out = append(out, fmt.Sprintf("o%02d", i))
		}
		return out
	}()
	noLeak := func(body string) {
		t.Helper()
		for _, id := range locked {
			require.NotContains(t, body, "Title-"+id)
			require.NotContains(t, body, "Company-"+id)
			require.NotContains(t, body, "apply.test/"+id)
			require.NotContains(t, body, `"`+id+`"`)
		}
	}
	before, body := feed("matches")
	noLeak(body)
	require.Len(t, before.Items, limits.VisibleMatches)
	require.Equal(t, min(3, limits.LockedPreview), *before.LockedCount)

	// Reject every visible match and one locked one.
	for i := 1; i <= limits.VisibleMatches; i++ {
		_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: fmt.Sprintf("o%02d", i), Vote: matching.VoteNotForMe})
		require.NoError(t, err)
	}
	_, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: locked[0], Vote: matching.VoteNotForMe})
	require.NoError(t, err)
	for _, f := range []string{"matches", "all"} {
		p, body := feed(f)
		noLeak(body)
		if f == "matches" {
			require.Empty(t, p.Items, "nothing moves up into the free slots")
			require.Equal(t, *before.LockedCount, *p.LockedCount, "the locked count does not change: it reveals nothing about which listings are locked")
		}
	}

	// Undo restores exactly the same set.
	for i := 1; i <= limits.VisibleMatches; i++ {
		_, err := fs.Delete(ctx, "c1", fmt.Sprintf("o%02d", i))
		require.NoError(t, err)
	}
	_, err = fs.Delete(ctx, "c1", locked[0])
	require.NoError(t, err)
	after, body := feed("matches")
	noLeak(body)
	require.Equal(t, before, after)
}
