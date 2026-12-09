//go:build integration

package v1_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/cache"
	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type nurseTitleSim struct{}

func (nurseTitleSim) TitleSimilarity(_ context.Context, _, jobTitles []string) ([]float64, error) {
	out := make([]float64, len(jobTitles))
	for i := range jobTitles {
		out[i] = 0.9
	}
	return out, nil
}

// A Nairobi nurse who only wants on-site roles has nothing above the floor:
// the empty state promises an email and offers exactly the widenings that
// would add matches; one tap applies it and the matches appear.
func TestEmptyState_SuggestsWideningsThatAddMatchesAndAppliesThem(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	mux := http.NewServeMux()
	v1.Mount(mux, &v1.Deps{
		DB: db, Matches: matching.NewStore(db), MatchEvents: matching.NewEventLog(db), Rules: matching.NewRulesStore(db),
		IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db), Reranker: matching.NoopReranker{},
		Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour),
		FreeTier:         freetier.AllPaid(), Titles: nurseTitleSim{}, DefaultMinScore: 0.70,
		EmptyStates: v1.NewEmptyStateCache(emptyStateCaches(), v1.EmptyStateCacheName),
	}, httpmw.NewCandidateAuth(nil))

	const cand = "u_empty"
	seedProfile(t, db, ctx, cand, "paid", "starter")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse', seniority='Senior',
		years_experience=8, preferred_locations='Nairobi, Kenya', remote_preference='onsite' WHERE id=$1`, cand)
	require.NoError(t, err)
	emb := unitVec1024(0)
	seedIndex(t, db, ctx, cand, emb, []string{"job"}, nil, 0.45)
	seedOpp(t, db, ctx, "opp_kampala", emb, "job", "UG")
	seedOpp(t, db, ctx, "opp_remote", emb, "job", "")
	seedOpp(t, db, ctx, "opp_london", emb, "job", "GB")
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET title='Registered Nurse',
		remote = (canonical_id = 'opp_remote'), issuing_entity = canonical_id`)
	require.NoError(t, err)

	type state struct {
		Empty  bool `json:"empty"`
		Alerts struct {
			Email      bool `json:"email"`
			DelayHours int  `json:"delay_hours"`
		} `json:"alerts"`
		Suggestions []matching.Widening `json:"suggestions"`
	}
	get := func() state {
		w := doMe(t, mux, "GET", "/api/me/matches/empty-state", nil, cand, "")
		require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
		var s state
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &s))
		return s
	}
	s := get()
	require.True(t, s.Empty)
	require.True(t, s.Alerts.Email, "digests are on by default, so the first match is emailed")
	owed := func() bool {
		var at sql.NullTime
		require.NoError(t, db.QueryRowContext(ctx, `SELECT first_match_owed_at FROM candidate_profiles WHERE id=$1`, cand).Scan(&at))
		return at.Valid
	}
	require.True(t, owed(), "seeing the empty state is what makes the first-match email owed")
	require.Zero(t, s.Alerts.DelayHours, "paid: no alert delay")
	offered := map[string]int{}
	for _, w := range s.Suggestions {
		offered[w.Kind] = w.Count
	}
	require.Equal(t, map[string]int{matching.WidenRemote: 1, matching.WidenNearby: 1}, offered,
		"only widenings that add matches; London stays out")

	w := doMe(t, mux, "POST", "/api/me/matches/widen", map[string]string{"kind": matching.WidenLevelAbove}, cand, "idem-widen-1")
	require.Equal(t, http.StatusConflict, w.Code, "an option not offered is refused: body=%s", w.Body.String())

	w = doMe(t, mux, "POST", "/api/me/matches/widen", map[string]string{"kind": matching.WidenNearby}, cand, "idem-widen-2")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var countries string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT preferred_countries FROM candidate_profiles WHERE id=$1`, cand).Scan(&countries))
	require.Equal(t, "UG, TZ, RW", countries, "the choice is saved in the preferences")

	require.False(t, owed(), "the widening's re-match put a match on the shortlist: the promise is settled")

	w = doMe(t, mux, "GET", "/api/me/matches", nil, cand, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "opp_kampala")
	require.NotContains(t, w.Body.String(), "opp_london")
	require.False(t, get().Empty)
}

// A seeker who turned email off is told no email is coming, and the
// promise only takes effect if they turn it back on.
func TestEmptyState_EmailOffIsNotPromised(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	mux := http.NewServeMux()
	v1.Mount(mux, &v1.Deps{
		DB: db, Matches: matching.NewStore(db), MatchEvents: matching.NewEventLog(db), Rules: matching.NewRulesStore(db),
		IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db), Reranker: matching.NoopReranker{},
		Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour),
		FreeTier:         freetier.AllPaid(), Titles: nurseTitleSim{}, DefaultMinScore: 0.70,
		EmptyStates: v1.NewEmptyStateCache(emptyStateCaches(), v1.EmptyStateCacheName),
	}, httpmw.NewCandidateAuth(nil))
	const cand = "u_email_off"
	seedProfile(t, db, ctx, cand, "paid", "starter")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse', email_digest='off' WHERE id=$1`, cand)
	require.NoError(t, err)
	seedIndex(t, db, ctx, cand, unitVec1024(0), []string{"job"}, nil, 0.45)

	for range 2 { // the second read is served from the cache
		w := doMe(t, mux, "GET", "/api/me/matches/empty-state", nil, cand, "")
		require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
		var s struct {
			Empty  bool `json:"empty"`
			Alerts struct {
				Email bool `json:"email"`
			} `json:"alerts"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &s))
		require.True(t, s.Empty)
		require.False(t, s.Alerts.Email)
	}
}

func emptyStateCaches() cache.Manager {
	m := cache.NewManager()
	m.AddCache(v1.EmptyStateCacheName, cache.NewInMemoryCache())
	return m
}

// The free tier learns no more than it could see: suggestion counts stop at
// the visible shortlist.
func TestEmptyState_FreeTierCountsAreCapped(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	store := matching.NewStore(db)
	limits := freetier.Default()
	mux := http.NewServeMux()
	v1.Mount(mux, &v1.Deps{
		DB: db, Matches: store, MatchEvents: matching.NewEventLog(db), Rules: matching.NewRulesStore(db),
		IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db), Reranker: matching.NoopReranker{},
		Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour),
		FreeTier:         &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: db}, Shortlist: store, MinScore: 0.70},
		Titles:           nurseTitleSim{}, DefaultMinScore: 0.70,
	}, httpmw.NewCandidateAuth(nil))

	const cand = "u_free_empty"
	seedProfile(t, db, ctx, cand, "free", "")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse', seniority='Senior',
		years_experience=8, preferred_locations='Nairobi, Kenya' WHERE id=$1`, cand)
	require.NoError(t, err)
	emb := unitVec1024(0)
	seedIndex(t, db, ctx, cand, emb, []string{"job"}, nil, 0.45)
	for i := 0; i < limits.VisibleMatches+4; i++ {
		seedOpp(t, db, ctx, "opp_ug_"+strconv.Itoa(i), emb, "job", "UG")
	}
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET title='Registered Nurse', issuing_entity = canonical_id`)
	require.NoError(t, err)

	w := doMe(t, mux, "GET", "/api/me/matches/empty-state", nil, cand, "")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var s struct {
		Alerts struct {
			DelayHours int `json:"delay_hours"`
		} `json:"alerts"`
		Suggestions []matching.Widening `json:"suggestions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &s))
	require.Equal(t, limits.AlertDelayHours, s.Alerts.DelayHours, "free alerts wait the free-tier delay")
	require.Len(t, s.Suggestions, 1)
	require.Equal(t, matching.WidenNearby, s.Suggestions[0].Kind)
	require.Equal(t, limits.VisibleMatches, s.Suggestions[0].Count)
	require.True(t, s.Suggestions[0].CountCapped)
}

func emptyStateMux(t *testing.T, db *sql.DB, tier *freetier.Gate) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	v1.Mount(mux, &v1.Deps{
		DB: db, Matches: matching.NewStore(db), MatchEvents: matching.NewEventLog(db), Rules: matching.NewRulesStore(db),
		IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db), Reranker: matching.NoopReranker{},
		Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour),
		FreeTier:         tier, Titles: nurseTitleSim{}, DefaultMinScore: 0.70,
		EmptyStates: v1.NewEmptyStateCache(emptyStateCaches(), v1.EmptyStateCacheName),
	}, httpmw.NewCandidateAuth(nil))
	return mux
}

func firstMatchCols(t *testing.T, ctx context.Context, db *sql.DB, cand string) (owed, alerted bool) {
	t.Helper()
	var o, a sql.NullTime
	require.NoError(t, db.QueryRowContext(ctx, `SELECT first_match_owed_at, first_match_alerted_at FROM candidate_profiles WHERE id=$1`, cand).Scan(&o, &a))
	return o.Valid, a.Valid
}

// A fan-out that writes the first match between the empty state's shortlist
// read and its mark saw nothing owed and sent no email: the handler reads
// again, answers with the match and makes no promise.
func TestEmptyState_FirstMatchWrittenDuringTheReadIsNotPromised(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	mux := emptyStateMux(t, db, freetier.AllPaid())
	const cand = "u_race"
	seedProfile(t, db, ctx, cand, "paid", "starter")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse' WHERE id=$1`, cand)
	require.NoError(t, err)
	seedIndex(t, db, ctx, cand, unitVec1024(0), []string{"job"}, nil, 0.45)
	seedOpp(t, db, ctx, "opp_race", unitVec1024(0), "job", "KE")

	restore := v1.SetEmptyStateAfterFirstRead(func(ctx context.Context, key string) {
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
			VALUES ('m-race', $1, 'opp_race', 'new', 0.95)`, key)
		require.NoError(t, err)
	})
	defer restore()

	w := doMe(t, mux, "GET", "/api/me/matches/empty-state", nil, cand, "")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var s struct {
		Empty bool `json:"empty"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &s))
	require.False(t, s.Empty, "the match written in the window is shown")
	owed, _ := firstMatchCols(t, ctx, db, cand)
	require.False(t, owed, "no promise for a seeker who already has a match")
}

// A free seeker whose first-match alert was just queued (it waits the
// free-tier delay, and its match may not show yet) is told an email is
// coming, and is not promised a second one.
func TestEmptyState_QueuedFirstMatchAlertIsNotPromisedAgain(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	store := matching.NewStore(db)
	limits := freetier.Default()
	require.Positive(t, limits.AlertDelayHours)
	mux := emptyStateMux(t, db, &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: db}, Shortlist: store, MinScore: 0.70})
	const cand = "u_queued"
	seedProfile(t, db, ctx, cand, "free", "")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse',
		first_match_alerted_at = now() - interval '1 minute' WHERE id=$1`, cand)
	require.NoError(t, err)
	seedIndex(t, db, ctx, cand, unitVec1024(0), []string{"job"}, nil, 0.45)

	get := func() bool {
		w := doMe(t, mux, "GET", "/api/me/matches/empty-state", nil, cand, "")
		require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
		var s struct {
			Empty  bool `json:"empty"`
			Alerts struct {
				Email bool `json:"email"`
			} `json:"alerts"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &s))
		require.True(t, s.Empty)
		return s.Alerts.Email
	}
	require.True(t, get(), "the queued alert is still coming")
	owed, _ := firstMatchCols(t, ctx, db, cand)
	require.False(t, owed, "no second promise while the first alert is on its way")

	// Once the delay has passed, an empty shortlist is a new promise.
	_, err = db.ExecContext(ctx, `UPDATE candidate_profiles SET first_match_alerted_at = now() - make_interval(hours => $2) - interval '1 minute' WHERE id=$1`,
		cand, limits.AlertDelayHours)
	require.NoError(t, err)
	require.True(t, get())
	owed, _ = firstMatchCols(t, ctx, db, cand)
	require.True(t, owed)
}

// A free seeker's widening saves the preference (background matching uses
// it) but matches nothing now: no automatic matching for free seekers.
func TestWiden_FreeSeekerSavesThePreferenceButIsNotMatched(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	store := matching.NewStore(db)
	mux := emptyStateMux(t, db, &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: store, MinScore: 0.70})

	const cand = "u_widen_free"
	seedProfile(t, db, ctx, cand, "free", "")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET current_title='Registered Nurse', seniority='Senior',
		years_experience=8, preferred_locations='Nairobi, Kenya', remote_preference='onsite' WHERE id=$1`, cand)
	require.NoError(t, err)
	emb := unitVec1024(0)
	seedIndex(t, db, ctx, cand, emb, []string{"job"}, nil, 0.45)
	seedOpp(t, db, ctx, "opp_kampala", emb, "job", "UG")
	_, err = db.ExecContext(ctx, `UPDATE opportunities SET title='Registered Nurse', issuing_entity = canonical_id`)
	require.NoError(t, err)

	w := doMe(t, mux, "POST", "/api/me/matches/widen", map[string]string{"kind": matching.WidenNearby}, cand, "idem-widen-free")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var res map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	require.Equal(t, true, res["subscription_required"])
	require.Equal(t, false, res["rematched"])
	var countries string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT preferred_countries FROM candidate_profiles WHERE id=$1`, cand).Scan(&countries))
	require.Contains(t, countries, "UG", "the choice is saved")
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_matches WHERE candidate_id=$1`, cand).Scan(&n))
	require.Zero(t, n, "nothing is matched for a free seeker")
}
