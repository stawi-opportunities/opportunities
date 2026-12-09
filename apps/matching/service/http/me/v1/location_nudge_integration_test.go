//go:build integration

package v1_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The location nudge is visible and reversible: two wrong-location votes on
// Berlin listings set "fewer on-site roles in Germany", the seeker's
// remaining Berlin match is retired by the rematch, the empty state and
// /me/location-nudge show it, and Reset clears it and brings the match back.
// Runs as the RLS-bound runtime role.
func TestLocationNudge_ShownRematchedAndReset(t *testing.T) {
	ctx := context.Background()
	owner, db := testhelpers.PostgresWithAppRole(t, ctx)
	fs := matching.NewFeedbackStore(db)
	deps := &v1.Deps{
		DB: db, Matches: matching.NewStore(db), MatchEvents: matching.NewEventLog(db), Rules: matching.NewRulesStore(db),
		IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db), Reranker: matching.NoopReranker{},
		Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour),
		FreeTier:         freetier.AllPaid(), Titles: nurseTitleSim{}, DefaultMinScore: 0.70,
		EmptyStates: v1.NewEmptyStateCache(emptyStateCaches(), v1.EmptyStateCacheName),
		Feedback:    fs,
	}
	mux := http.NewServeMux()
	v1.Mount(mux, deps, httpmw.NewCandidateAuth(nil))
	nudge := httpmw.NewCandidateAuth(nil)(v1.LocationNudgeHandler(deps))
	mux.Handle("GET /me/location-nudge", nudge)
	mux.Handle("DELETE /me/location-nudge", nudge)

	const cand = "u_nudge"
	seedProfile(t, owner, ctx, cand, "paid", "starter")
	_, err := owner.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse', seniority='Senior',
		years_experience=8 WHERE id=$1`, cand)
	require.NoError(t, err)
	emb := unitVec1024(0)
	seedIndex(t, owner, ctx, cand, emb, []string{"job"}, nil, 0.45)
	for _, id := range []string{"opp_ber1", "opp_ber2", "opp_ber3"} {
		seedOpp(t, owner, ctx, id, emb, "job", "DE")
	}
	_, err = owner.ExecContext(ctx, `UPDATE opportunities SET title='Registered Nurse', issuing_entity=canonical_id,
		attributes = jsonb_build_object('location_text', 'Berlin')`)
	require.NoError(t, err)
	_, err = owner.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		VALUES ('m_ber3', $1, 'opp_ber3', 'new', 0.9)`, cand)
	require.NoError(t, err)
	status := func() string {
		var s string
		require.NoError(t, owner.QueryRowContext(ctx, `SELECT status FROM candidate_matches WHERE match_id = 'm_ber3'`).Scan(&s))
		return s
	}
	read := func() []string {
		w := doMe(t, mux, "GET", "/me/location-nudge", nil, cand, "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var r struct {
			Countries []string `json:"countries"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &r))
		return r.Countries
	}
	require.Equal(t, []string{}, read())

	for _, o := range []string{"opp_ber1", "opp_ber2"} {
		_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: cand, OpportunityID: o, Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLocation})
		require.NoError(t, err)
	}
	require.NoError(t, deps.RematchAfterNudge(ctx, cand))
	require.Equal(t, "retired", status(), "the rematch retires the on-site Berlin match")
	require.Equal(t, []string{"DE"}, read())

	w := doMe(t, mux, "GET", "/api/me/matches/empty-state", nil, cand, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var es struct {
		Empty          bool     `json:"empty"`
		AvoidCountries []string `json:"avoid_countries"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &es))
	require.True(t, es.Empty)
	require.Equal(t, []string{"DE"}, es.AvoidCountries, "the empty state offers the reset")

	w = doMe(t, mux, "DELETE", "/me/location-nudge", nil, cand, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.JSONEq(t, `{"countries":[],"rematched":true}`, w.Body.String())
	require.Equal(t, []string{}, read())
	require.Equal(t, "new", status(), "reset brings the match back")
	var dirty sql.NullTime
	require.NoError(t, owner.QueryRowContext(ctx, `SELECT match_avoid_dirty_at FROM candidate_profiles WHERE id = $1`, cand).Scan(&dirty))
	require.False(t, dirty.Valid, "a completed rematch (apply and gap-fill) clears the mark")

	w = doMe(t, mux, "GET", "/api/me/matches/empty-state", nil, cand, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &es))
	require.False(t, es.Empty, "the restored match fills the shortlist (the cache was dropped)")
}

// The re-match after a location nudge changes runs for a subscriber only:
// a free seeker's matches are updated, nothing new is matched.
func TestRematchAfterNudge_MatchesOnlySubscribers(t *testing.T) {
	ctx := context.Background()
	owner, db := testhelpers.PostgresWithAppRole(t, ctx)
	store := matching.NewStore(db)
	deps := &v1.Deps{
		DB: db, Matches: store, MatchEvents: matching.NewEventLog(db), Rules: matching.NewRulesStore(db),
		IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db), Reranker: matching.NoopReranker{},
		Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour),
		FreeTier:         &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: store, MinScore: 0.70},
		Titles:           nurseTitleSim{}, DefaultMinScore: 0.70,
		EmptyStates: v1.NewEmptyStateCache(emptyStateCaches(), v1.EmptyStateCacheName),
		Feedback:    matching.NewFeedbackStore(db),
	}
	emb := unitVec1024(0)
	seedOpp(t, owner, ctx, "opp_nudge_ke", emb, "job", "KE")
	_, err := owner.ExecContext(ctx, `UPDATE opportunities SET title='Registered Nurse', issuing_entity=canonical_id`)
	require.NoError(t, err)
	for _, tc := range []struct {
		cand, sub, plan string
		want            bool
	}{
		{"u_nudge_free", "free", "", false},
		{"u_nudge_paid", "paid", "starter", true},
	} {
		seedProfile(t, owner, ctx, tc.cand, tc.sub, tc.plan)
		_, err := owner.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse', seniority='Senior',
			years_experience=8 WHERE id=$1`, tc.cand)
		require.NoError(t, err)
		seedIndex(t, owner, ctx, tc.cand, emb, []string{"job"}, nil, 0.45)
		require.NoError(t, deps.RematchAfterNudge(ctx, tc.cand))
		var n int
		require.NoError(t, owner.QueryRowContext(ctx, `SELECT count(*) FROM candidate_matches WHERE candidate_id = $1`, tc.cand).Scan(&n))
		require.Equal(t, tc.want, n > 0, tc.cand)
	}
}
