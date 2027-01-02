//go:build integration

package matching_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// feedbackDBs returns the owner (superuser, fixtures) and app (subject to
// RLS, the code under test) handles on one migrated database.
func feedbackDBs(t *testing.T) (owner, app *sql.DB, ctx context.Context) {
	t.Helper()
	ctx = context.Background()
	owner, app = testhelpers.PostgresWithAppRole(t, ctx)
	return owner, app, ctx
}

type listing struct {
	id, country, location string
	remote                bool
}

func insertListings(t *testing.T, ctx context.Context, db *sql.DB, ls ...listing) {
	t.Helper()
	for _, l := range ls {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, country, remote, attributes)
			VALUES ($1, $5, 'job', 'Accountant', 'https://x.test/' || $5, 'active', false, NULLIF($2, ''), $3, jsonb_build_object('location_text', $4::text))`,
			l.id, l.country, l.remote, l.location, l.id)
		require.NoError(t, err)
	}
}

func insertMatches(t *testing.T, ctx context.Context, db *sql.DB, cand string, opps ...string) {
	t.Helper()
	ms := make([]matching.Match, 0, len(opps))
	for i, o := range opps {
		ms = append(ms, matching.Match{MatchID: "m_" + cand + "_" + o, CandidateID: cand, OpportunityID: o,
			Status: matching.StatusNew, Score: 0.9 - float64(i)*0.01, Metadata: map[string]any{"path": "gap"}})
	}
	require.NoError(t, matching.NewStore(db).UpsertMatches(ctx, ms))
}

func feedIDs(t *testing.T, ctx context.Context, db *sql.DB, cand string, f matching.FeedFilter) []string {
	t.Helper()
	page, err := matching.NewStore(db).ListOpportunitiesForCandidate(ctx, matching.ListOpportunitiesParams{
		CandidateID: cand, Filter: f, Limit: 50, MinScore: 0.7,
	})
	require.NoError(t, err)
	ids := []string{}
	for _, it := range page.Items {
		ids = append(ids, it.OpportunityID)
	}
	return ids
}

func TestFeedback_PutIsIdempotentAndLastVoteWins(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "o1", country: "KE"})
	insertMatches(t, ctx, owner, "c1", "o1")
	fs := matching.NewFeedbackStore(app)

	res, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o1", Vote: matching.VoteGood, Source: "shortlist"})
	require.NoError(t, err)
	require.Equal(t, matching.VoteGood, res.Feedback.Vote)
	_, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o1", Vote: matching.VoteGood, Source: "shortlist"})
	require.NoError(t, err, "the same vote twice is fine")
	res, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o1", Vote: matching.VoteNotForMe,
		Reason: matching.ReasonOther, ReasonText: "  too   far  away ", Source: "listing"})
	require.NoError(t, err)
	require.Equal(t, "too far away", res.Feedback.ReasonText)

	var n int
	var vote, reason, matchID, source string
	var score sql.NullFloat64
	require.NoError(t, owner.QueryRowContext(ctx, `SELECT count(*) OVER (), vote, reason, match_id, match_score, source
		FROM candidate_match_feedback WHERE candidate_id = 'c1'`).Scan(&n, &vote, &reason, &matchID, &score, &source))
	require.Equal(t, 1, n, "one row per candidate and listing")
	require.Equal(t, matching.VoteNotForMe, vote, "the last vote wins")
	require.Equal(t, matching.ReasonOther, reason)
	require.Equal(t, "m_c1_o1", matchID, "the vote records the match it was cast on")
	require.InDelta(t, 0.9, score.Float64, 1e-9)
	require.Equal(t, "listing", source)

	got, err := fs.Get(ctx, "c1", []string{"o1", "o_missing"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, matching.VoteNotForMe, got["o1"].Vote)

	_, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o_missing", Vote: matching.VoteGood})
	require.ErrorIs(t, err, matching.ErrListingNotFound)
	_, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o1", Vote: "meh"})
	require.ErrorIs(t, err, matching.ErrFeedbackInvalid)

	_, err = fs.Delete(ctx, "c1", "o1")
	require.NoError(t, err)
	_, err = fs.Delete(ctx, "c1", "o1")
	require.NoError(t, err, "undo is idempotent")
	got, err = fs.Get(ctx, "c1", []string{"o1"})
	require.NoError(t, err)
	require.Empty(t, got)
}

// Concurrent votes on one pair leave exactly one row holding one of them.
func TestFeedback_ConcurrentVotesKeepOneRow(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "o1", country: "KE"})
	fs := matching.NewFeedbackStore(app)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			vote := matching.VoteGood
			if i%2 == 1 {
				vote = matching.VoteNotForMe
			}
			_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o1", Vote: vote})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var n int
	require.NoError(t, owner.QueryRowContext(ctx, `SELECT count(*) FROM candidate_match_feedback`).Scan(&n))
	require.Equal(t, 1, n)
}

// Row-level security: a candidate can only read and write their own
// feedback, an unbound transaction sees nothing, and the service scope
// reads every row but writes none.
func TestFeedback_RLSIsolation(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "o1", country: "KE"}, listing{id: "o2", country: "KE"})
	fs := matching.NewFeedbackStore(app)
	_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "alice", OpportunityID: "o1", Vote: matching.VoteNotForMe, Reason: matching.ReasonPay})
	require.NoError(t, err)
	_, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "bob", OpportunityID: "o2", Vote: matching.VoteGood})
	require.NoError(t, err)

	// Through the store: each sees only their own vote.
	got, err := fs.Get(ctx, "bob", []string{"o1", "o2"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Contains(t, got, "o2")
	hidden, err := fs.HiddenOpportunityIDs(ctx, "bob")
	require.NoError(t, err)
	require.Empty(t, hidden, "alice's not-for-me never hides anything for bob")

	countAs := func(bind string, args ...any) int {
		t.Helper()
		tx, err := app.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		if bind != "" {
			_, err = tx.ExecContext(ctx, bind, args...)
			require.NoError(t, err)
		}
		var n int
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT count(*) FROM candidate_match_feedback`).Scan(&n))
		return n
	}
	// Even a query that forgets the candidate filter sees only bound rows.
	require.Equal(t, 0, countAs(""), "no binding: no rows")
	require.Equal(t, 1, countAs(`SELECT set_config('stawi.feedback_candidate', $1, true)`, "bob"))
	require.Equal(t, 2, countAs(`SELECT set_config('stawi.feedback_scope', 'service', true)`))
	var n int
	require.NoError(t, app.QueryRowContext(ctx, `SELECT count(*) FROM candidate_match_feedback`).Scan(&n))
	require.Equal(t, 0, n, "an autocommit statement outside any binding sees nothing")

	// The binding is transaction-local: it does not leak to the next
	// transaction on the pool.
	for i := 0; i < 5; i++ {
		require.Equal(t, 0, countAs(""))
	}

	writeAs := func(bind, stmt string, args ...any) (int64, error) {
		t.Helper()
		tx, err := app.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, bind)
		require.NoError(t, err)
		res, err := tx.ExecContext(ctx, stmt, args...)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	// bob cannot write a row for alice …
	_, err = writeAs(`SELECT set_config('stawi.feedback_candidate', 'bob', true)`,
		`INSERT INTO candidate_match_feedback (candidate_id, opportunity_id, vote) VALUES ('alice', 'o2', 'good')`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "row-level security")
	// … nor change or delete hers …
	affected, err := writeAs(`SELECT set_config('stawi.feedback_candidate', 'bob', true)`,
		`UPDATE candidate_match_feedback SET vote = 'good' WHERE candidate_id = 'alice'`)
	require.NoError(t, err)
	require.Zero(t, affected)
	affected, err = writeAs(`SELECT set_config('stawi.feedback_candidate', 'bob', true)`,
		`DELETE FROM candidate_match_feedback WHERE candidate_id = 'alice'`)
	require.NoError(t, err)
	require.Zero(t, affected)
	// … nor move his own row to her.
	_, err = writeAs(`SELECT set_config('stawi.feedback_candidate', 'bob', true)`,
		`UPDATE candidate_match_feedback SET candidate_id = 'alice' WHERE candidate_id = 'bob'`)
	require.Error(t, err)
	// The service scope reads but cannot write, change or delete.
	_, err = writeAs(`SELECT set_config('stawi.feedback_scope', 'service', true)`,
		`INSERT INTO candidate_match_feedback (candidate_id, opportunity_id, vote) VALUES ('mallory', 'o2', 'good')`)
	require.Error(t, err)
	affected, err = writeAs(`SELECT set_config('stawi.feedback_scope', 'service', true)`,
		`UPDATE candidate_match_feedback SET vote = 'good'`)
	require.NoError(t, err)
	require.Zero(t, affected)
	affected, err = writeAs(`SELECT set_config('stawi.feedback_scope', 'service', true)`,
		`DELETE FROM candidate_match_feedback`)
	require.NoError(t, err)
	require.Zero(t, affected)

	var vote string
	require.NoError(t, owner.QueryRowContext(ctx, `SELECT vote FROM candidate_match_feedback WHERE candidate_id = 'alice'`).Scan(&vote))
	require.Equal(t, matching.VoteNotForMe, vote, "alice's vote is untouched")
}

// not_for_me hides the listing from the shortlist and the digest at once
// (under RLS, so the binding is proven to work); undo brings it back; a
// good vote hides nothing.
func TestFeedback_NotForMeHidesFromShortlistAndDigest(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "o1", country: "KE"}, listing{id: "o2", country: "KE"}, listing{id: "o3", country: "KE"})
	insertMatches(t, ctx, owner, "c1", "o1", "o2", "o3")
	insertMatches(t, ctx, owner, "c2", "o1")
	fs := matching.NewFeedbackStore(app)
	store := matching.NewStore(app)

	_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o1", Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongField})
	require.NoError(t, err)
	_, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o2", Vote: matching.VoteGood})
	require.NoError(t, err)

	require.Equal(t, []string{"o2", "o3"}, feedIDs(t, ctx, app, "c1", matching.FilterMatches))
	require.ElementsMatch(t, []string{"o2", "o3"}, feedIDs(t, ctx, app, "c1", matching.FilterAll))
	require.Equal(t, []string{"o1"}, feedIDs(t, ctx, app, "c2", matching.FilterMatches), "another seeker still sees it")

	digest, err := store.ListTopUnseenMatchesForDigest(ctx, "c1", "email", 0.01, 3)
	require.NoError(t, err)
	var dig []string
	for _, d := range digest {
		dig = append(dig, d.OpportunityID)
	}
	require.Equal(t, []string{"o2", "o3"}, dig)
	hidden, err := fs.HiddenOpportunityIDs(ctx, "c1")
	require.NoError(t, err)
	require.Equal(t, map[string]struct{}{"o1": {}}, hidden)

	// A saved listing stays on the all feed (they kept it on purpose).
	_, err = owner.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ('c1', 'o1')`)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"o1", "o2", "o3"}, feedIDs(t, ctx, app, "c1", matching.FilterAll))
	require.Equal(t, []string{"o2", "o3"}, feedIDs(t, ctx, app, "c1", matching.FilterMatches))

	_, err = fs.Delete(ctx, "c1", "o1")
	require.NoError(t, err)
	require.Equal(t, []string{"o1", "o2", "o3"}, feedIDs(t, ctx, app, "c1", matching.FilterMatches), "undo restores it")
}

// A match recovered by auto-widening obeys the same not-for-me suppression
// as any other match on the shortlist and digest, and keeps its why reason.
func TestFeedback_NotForMeHidesWidenedMatches(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "w1", country: "KE"}, listing{id: "w2", country: "KE"})
	fit := map[string]any{
		"why":         "Matches your 4 years as Nurse · Nairobi, Kenya · Mid level",
		"explanation": map[string]any{"summary": "1 requirement matched from your CV/profile.", "model_version": "deterministic-1"},
	}
	ms := []matching.Match{
		{MatchID: "m_w1", CandidateID: "c1", OpportunityID: "w1", Status: matching.StatusNew, Score: 0.88,
			Metadata: map[string]any{"path": "gap", "fit": fit, "widened": map[string]any{"kinds": []string{matching.WidenRemote}}}},
		{MatchID: "m_w2", CandidateID: "c1", OpportunityID: "w2", Status: matching.StatusNew, Score: 0.82,
			Metadata: map[string]any{"path": "gap", "fit": fit, "widened": map[string]any{"kinds": []string{matching.WidenLevelBelow}}}},
	}
	require.NoError(t, matching.NewStore(owner).UpsertMatches(ctx, ms))

	fs := matching.NewFeedbackStore(app)
	_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "w1", Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongField})
	require.NoError(t, err)

	store := matching.NewStore(app)
	sl, err := store.FreeShortlist(ctx, "c1", 3, 5, 0.70)
	require.NoError(t, err)
	require.Len(t, sl.Rows, 1)
	require.Equal(t, "w2", sl.Rows[0].OpportunityID, "the rejected widened match stays hidden")
	require.Contains(t, sl.Rows[0].Reason, "Matches your 4 years as Nurse")
	require.NotNil(t, sl.Rows[0].FitExplanation)

	digest, err := store.ListTopUnseenMatchesForDigest(ctx, "c1", "email", 0.01, 3)
	require.NoError(t, err)
	require.Len(t, digest, 1)
	require.Equal(t, "w2", digest[0].OpportunityID)
}

// "Wrong location" on two on-site listings in one country nudges the
// seeker away from that country; one vote, remote listings and stated
// countries do not; undo takes the nudge back.
func TestFeedback_WrongLocationNudgesLocationPreference(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner,
		listing{id: "de1", country: "DE", location: "Berlin"},
		listing{id: "de2", location: "Munich, Germany"},
		listing{id: "de3", country: "DE", location: "Remote", remote: true},
		listing{id: "gb1", country: "GB", location: "London"},
		listing{id: "gb2", country: "GB", location: "Manchester"},
		listing{id: "multi", location: "London or Berlin"},
	)
	_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('cp1', 'c1')`)
	require.NoError(t, err)
	require.NoError(t, candidatestore.PutProfileFields(ctx, owner, "cp1", &candidatestore.ProfileFields{
		TargetJobTitle: "Accountant", Countries: []string{"Kenya", "United Kingdom"}, Locations: []string{"Nairobi"},
	}))
	fs := matching.NewFeedbackStore(app)
	wrongLoc := func(opp string) matching.FeedbackResult {
		t.Helper()
		res, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: opp, Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLocation})
		require.NoError(t, err)
		return res
	}
	avoid := func() []string {
		t.Helper()
		var a []string
		rows, err := owner.QueryContext(ctx, `SELECT unnest(match_avoid_countries) FROM candidate_profiles WHERE id = 'cp1'`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			a = append(a, s)
		}
		return a
	}

	res := wrongLoc("de1")
	require.False(t, res.AvoidChanged, "one vote is not a pattern")
	require.Empty(t, avoid())
	res = wrongLoc("de3")
	require.False(t, res.AvoidChanged, "a remote listing never moves the location preference")
	res = wrongLoc("multi")
	require.False(t, res.AvoidChanged, "nor does a listing in several countries")
	res = wrongLoc("de2")
	require.True(t, res.AvoidChanged)
	require.Equal(t, []string{"DE"}, res.AvoidCountries)
	require.Equal(t, []string{"DE"}, avoid())
	// Re-voting the same listing does not count twice.
	res = wrongLoc("de2")
	require.False(t, res.AvoidChanged)

	// GB is stated: stored, but the seeker profile never applies it.
	wrongLoc("gb1")
	wrongLoc("gb2")
	require.ElementsMatch(t, []string{"DE", "GB"}, avoid())
	p, err := candidatestore.LoadSeekerProfile(ctx, owner, "c1")
	require.NoError(t, err)
	require.Equal(t, []string{"DE"}, p.AvoidCountries, "stated preferences win over feedback")
	require.Equal(t, matching.LocationBlocked, matching.LocationFit(p, matching.JobFacts{Title: "Accountant", Country: "DE", LocationText: "Hamburg"}))
	require.Equal(t, matching.LocationMatch, matching.LocationFit(p, matching.JobFacts{Title: "Accountant", Country: "GB", LocationText: "Leeds"}))

	// Changing the vote to good takes the nudge back.
	res, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "de1", Vote: matching.VoteGood})
	require.NoError(t, err)
	require.True(t, res.AvoidChanged)
	require.Equal(t, []string{"GB"}, avoid())
	// So does undo.
	res, err = fs.Delete(ctx, "c1", "gb1")
	require.NoError(t, err)
	require.True(t, res.AvoidChanged)
	require.Empty(t, avoid())
}

func TestFeedback_MetricsExportAndSupplyGaps(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "o1", country: "KE"}, listing{id: "o2", country: "KE"}, listing{id: "o3", country: "KE"})
	insertMatches(t, ctx, owner, "c1", "o1", "o2", "o3")
	insertMatches(t, ctx, owner, "c2", "o1")
	fs := matching.NewFeedbackStore(app)
	for _, in := range []matching.FeedbackInput{
		{CandidateID: "c1", OpportunityID: "o1", Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLevel},
		{CandidateID: "c1", OpportunityID: "o2", Vote: matching.VoteNotForMe, Reason: matching.ReasonAlreadyApplied},
		{CandidateID: "c1", OpportunityID: "o3", Vote: matching.VoteGood},
		{CandidateID: "c2", OpportunityID: "o1", Vote: matching.VoteNotForMe},
	} {
		_, err := fs.Put(ctx, in)
		require.NoError(t, err)
	}

	m, err := fs.Metrics(ctx, time.Now().Add(-time.Hour), 0.5)
	require.NoError(t, err)
	require.Equal(t, 4, m.Votes)
	require.Equal(t, 1, m.Good)
	require.Equal(t, 3, m.NotForMe)
	require.Equal(t, 2, m.Voters)
	require.Equal(t, 4, m.ShortlistMatches)
	require.Equal(t, 4, m.Voted)
	require.InDelta(t, 1.0, m.FeedbackRate, 1e-9)
	require.InDelta(t, 0.75, m.NotForMeRate, 1e-9)
	byReason := map[string]int{}
	for _, r := range m.NotForMeByReason {
		byReason[r.Reason] = r.Votes
	}
	require.Equal(t, map[string]int{"wrong_level": 1, "wrong_field": 0, "wrong_location": 0, "pay": 0,
		"already_applied": 1, "other": 0, "none": 1}, byReason)

	got := map[string][]matching.FeedbackLabel{}
	require.NoError(t, fs.ExportLabels(ctx, time.Now().Add(-time.Hour), func(cand string, labels []matching.FeedbackLabel) error {
		got[cand] = labels
		return nil
	}))
	require.Len(t, got, 2)
	labels := map[string]string{}
	for _, l := range got["c1"] {
		labels[l.ListingID] = l.Label
	}
	require.Equal(t, map[string]string{"o1": matching.LabelNotRelevant, "o2": matching.LabelRelevant, "o3": matching.LabelRelevant}, labels)
	stop := errors.New("stop")
	require.ErrorIs(t, fs.ExportLabels(ctx, time.Now().Add(-time.Hour), func(string, []matching.FeedbackLabel) error { return stop }), stop)

	// Supply gaps: c1 has o2, o3 left on the shortlist (thin), c2 none
	// (empty). A group is only reported from matching.MinGroupSize seekers.
	addSeeker := func(id, pid, title string) {
		t.Helper()
		_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, target_job_title, preferred_countries) VALUES ($1, $2, $3, 'Kenya')`,
			id, pid, title)
		require.NoError(t, err)
		_, err = owner.ExecContext(ctx, `INSERT INTO candidate_match_indexes (candidate_id, embedding) VALUES ($1, array_fill(0.01, ARRAY[1024])::vector)`, pid)
		require.NoError(t, err)
	}
	addSeeker("cp1", "c1", "Senior Accountant")
	addSeeker("cp2", "c2", "Accountant (Audit)")
	for i := 3; i <= 4; i++ {
		addSeeker(fmt.Sprintf("cp%d", i), fmt.Sprintf("c%d", i), "Accountant")
	}
	gaps, err := matching.SupplyGaps(ctx, app, matching.SupplyGapOptions{Floor: 0.5, Thin: 3})
	require.NoError(t, err)
	require.Empty(t, gaps, "four seekers: below the minimum group size, nothing is reported")
	gaps, err = matching.SupplyGaps(ctx, app, matching.SupplyGapOptions{Floor: 0.5, Thin: 3, MinSeekers: 1})
	require.NoError(t, err)
	require.Empty(t, gaps, "the minimum group size cannot be lowered")
	addSeeker("cp5", "c5", "Accountant")
	gaps, err = matching.SupplyGaps(ctx, app, matching.SupplyGapOptions{Floor: 0.5, Thin: 3})
	require.NoError(t, err)
	require.Equal(t, []matching.SupplyGap{{Occupation: "accountant", Country: "KE", Seekers: 5, Empty: 4, Thin: 1, GapShare: 1}}, gaps)

	// c1's remaining matches close: a closed job fills no shortlist.
	_, err = owner.ExecContext(ctx, `UPDATE opportunities SET deadline = now() - interval '1 second' WHERE canonical_id IN ('o2', 'o3')`)
	require.NoError(t, err)
	gaps, err = matching.SupplyGaps(ctx, app, matching.SupplyGapOptions{Floor: 0.5, Thin: 3})
	require.NoError(t, err)
	require.Equal(t, []matching.SupplyGap{{Occupation: "accountant", Country: "KE", Seekers: 5, Empty: 5, GapShare: 1}}, gaps)
}

// Two wrong-location votes cast at the same moment still add up (the
// profile's compare-and-set), and the nudge expires with its votes.
func TestFeedback_LocationNudgeIsRaceFreeAndExpires(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "de1", country: "DE", location: "Berlin"}, listing{id: "de2", country: "DE", location: "Hamburg"})
	_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('cp1', 'c1')`)
	require.NoError(t, err)
	require.NoError(t, candidatestore.PutProfileFields(ctx, owner, "cp1", &candidatestore.ProfileFields{
		TargetJobTitle: "Accountant", Countries: []string{"Kenya"},
	}))
	fs := matching.NewFeedbackStore(app)
	for round := 0; round < 5; round++ {
		var wg sync.WaitGroup
		for _, opp := range []string{"de1", "de2"} {
			wg.Add(1)
			go func(opp string) {
				defer wg.Done()
				_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: opp, Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLocation})
				require.NoError(t, err)
			}(opp)
		}
		wg.Wait()
		var avoid []string
		var until sql.NullTime
		var raw string
		require.NoError(t, owner.QueryRowContext(ctx, `SELECT array_to_string(match_avoid_countries, ','), match_avoid_until FROM candidate_profiles WHERE id = 'cp1'`).Scan(&raw, &until))
		if raw != "" {
			avoid = []string{raw}
		}
		require.Equal(t, []string{"DE"}, avoid, "round %d", round)
		require.True(t, until.Valid)
		require.WithinDuration(t, time.Now().Add(180*24*time.Hour), until.Time, time.Hour)
		for _, opp := range []string{"de1", "de2"} {
			_, err := fs.Delete(ctx, "c1", opp)
			require.NoError(t, err)
		}
	}

	for _, opp := range []string{"de1", "de2"} {
		_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: opp, Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLocation})
		require.NoError(t, err)
	}
	p, err := candidatestore.LoadSeekerProfile(ctx, owner, "c1")
	require.NoError(t, err)
	require.Equal(t, []string{"DE"}, p.AvoidCountries)
	_, err = owner.ExecContext(ctx, `UPDATE candidate_profiles SET match_avoid_until = now() - interval '1 day' WHERE id = 'cp1'`)
	require.NoError(t, err)
	p, err = candidatestore.LoadSeekerProfile(ctx, owner, "c1")
	require.NoError(t, err)
	require.Empty(t, p.AvoidCountries, "an expired nudge no longer applies")
}

// Not-for-me listings leave /api/me/matches. On the free shortlist they
// keep their slot (the visible set is the top N with them included), so no
// locked match moves up; they are not shown, the locked count is unchanged,
// and undo restores exactly the same set.
func TestFeedback_NotForMeLeavesListByCandidateAndKeepsFreeSlots(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "o1", country: "KE"}, listing{id: "o2", country: "KE"},
		listing{id: "o3", country: "KE"}, listing{id: "o4", country: "KE"}, listing{id: "o5", country: "KE"})
	insertMatches(t, ctx, owner, "c1", "o1", "o2", "o3", "o4", "o5")
	fs := matching.NewFeedbackStore(app)
	store := matching.NewStore(app)
	shown := func(sl matching.FreeShortlist) []string {
		ids := []string{}
		for _, r := range sl.Rows {
			ids = append(ids, r.OpportunityID)
		}
		return ids
	}
	before, err := store.FreeShortlist(ctx, "c1", 2, 5, 0.5)
	require.NoError(t, err)
	require.Equal(t, []string{"o1", "o2"}, before.Unlocked)
	require.Equal(t, 3, before.LockedCount)

	for _, o := range []string{"o1", "o4"} {
		_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: o, Vote: matching.VoteNotForMe})
		require.NoError(t, err)
	}
	page, err := store.ListByCandidate(ctx, matching.ListByCandidateParams{CandidateID: "c1", Limit: 10})
	require.NoError(t, err)
	var ids []string
	for _, m := range page.Items {
		ids = append(ids, m.OpportunityID)
	}
	require.Equal(t, []string{"o2", "o3", "o5"}, ids)

	sl, err := store.FreeShortlist(ctx, "c1", 2, 5, 0.5)
	require.NoError(t, err)
	require.Equal(t, []string{"o1", "o2"}, sl.Unlocked, "the rejected match keeps its slot: o3 does not move up")
	require.Equal(t, []string{"o2"}, shown(sl))
	require.Equal(t, 3, sl.LockedCount, "a rejected locked match (o4) still counts: the count is no oracle for which listings are locked")

	has, err := store.HasShownMatch(ctx, "c1", 2, 0.5)
	require.NoError(t, err)
	require.True(t, has)
	_, err = fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: "o2", Vote: matching.VoteNotForMe})
	require.NoError(t, err)
	has, err = store.HasShownMatch(ctx, "c1", 2, 0.5)
	require.NoError(t, err)
	require.False(t, has, "every visible match rejected: the free shortlist reads as empty")
	has, err = store.HasShownMatch(ctx, "c1", 0, 0.5)
	require.NoError(t, err)
	require.True(t, has, "a paid seeker still has o3 and o5")

	for _, o := range []string{"o1", "o2", "o4"} {
		_, err := fs.Delete(ctx, "c1", o)
		require.NoError(t, err)
	}
	after, err := store.FreeShortlist(ctx, "c1", 2, 5, 0.5)
	require.NoError(t, err)
	require.Equal(t, before, after, "undo restores exactly the same set")
}

// The seeker can reset the nudge: earlier votes stop counting, new ones
// count again; an expired nudge reads as empty and the sweep clears it.
func TestFeedback_LocationNudgeResetAndExpiry(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner,
		listing{id: "de1", country: "DE", location: "Berlin"}, listing{id: "de2", country: "DE", location: "Hamburg"},
		listing{id: "de3", country: "DE", location: "Munich"}, listing{id: "de4", country: "DE", location: "Bonn"})
	for _, row := range [][2]string{{"cp1", "c1"}, {"cp2", "c2"}} {
		_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ($1, $2)`, row[0], row[1])
		require.NoError(t, err)
	}
	fs := matching.NewFeedbackStore(app)
	wrong := func(cand, opp string) matching.FeedbackResult {
		t.Helper()
		res, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: cand, OpportunityID: opp, Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLocation})
		require.NoError(t, err)
		return res
	}
	wrong("c1", "de1")
	wrong("c1", "de2")
	st, err := fs.AvoidState(ctx, "c1")
	require.NoError(t, err)
	require.Equal(t, []string{"DE"}, st.Countries)
	require.NotNil(t, st.Until)

	before, err := fs.ResetAvoid(ctx, "c1")
	require.NoError(t, err)
	require.Equal(t, []string{"DE"}, before)
	st, err = fs.AvoidState(ctx, "c1")
	require.NoError(t, err)
	require.Empty(t, st.Countries)
	require.Nil(t, st.Until)
	res := wrong("c1", "de3")
	require.Empty(t, res.AvoidCountries, "votes before the reset no longer count")
	res = wrong("c1", "de4")
	require.Equal(t, []string{"DE"}, res.AvoidCountries, "two new votes count again")
	_, err = fs.ResetAvoid(ctx, "nobody")
	require.ErrorIs(t, err, matching.ErrNoProfile)

	wrong("c2", "de1")
	wrong("c2", "de2")
	_, err = owner.ExecContext(ctx, `UPDATE candidate_profiles SET match_avoid_until = now() - interval '1 minute' WHERE id = 'cp2'`)
	require.NoError(t, err)
	st, err = fs.AvoidState(ctx, "c2")
	require.NoError(t, err)
	require.Empty(t, st.Countries, "an expired nudge reads as empty")
	keys, err := fs.ExpireAvoid(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"c2"}, keys, "only the lapsed nudge is cleared")
	keys, err = fs.ExpireAvoid(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, keys)
	st, err = fs.AvoidState(ctx, "c1")
	require.NoError(t, err)
	require.Equal(t, []string{"DE"}, st.Countries, "a nudge in force is left alone")
}

// Matches follow the avoid list: untouched on-site matches in an avoided
// country are retired, and come back when the country leaves the list;
// remote, other-country and acted-on matches are never touched, nor a
// match the fit rules have retired since; restores respect the weekly
// budget; the profile's dirty mark is cleared.
func TestStore_ApplyAvoidToMatches(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner,
		listing{id: "de_site", country: "DE", location: "Berlin"},
		listing{id: "de_remote", country: "DE", location: "Remote", remote: true},
		listing{id: "ke_site", country: "KE", location: "Nairobi"},
		listing{id: "de_viewed", country: "DE", location: "Hamburg"},
		listing{id: "de_fit", country: "DE", location: "Bonn"})
	insertMatches(t, ctx, owner, "c1", "de_site", "de_remote", "ke_site", "de_viewed", "de_fit")
	_, err := owner.ExecContext(ctx, `UPDATE candidate_matches SET status = 'viewed', viewed_at = now() WHERE opportunity_id = 'de_viewed'`)
	require.NoError(t, err)
	_, err = owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, match_avoid_countries, match_avoid_dirty_at)
		VALUES ('cp1', 'c1', '{DE}', now())`)
	require.NoError(t, err)
	setAvoid := func(list string) {
		t.Helper()
		_, err := owner.ExecContext(ctx, `UPDATE candidate_profiles SET match_avoid_countries = $1::text[], match_avoid_dirty_at = now() WHERE id = 'cp1'`, list)
		require.NoError(t, err)
	}
	dirty := func() bool {
		var d sql.NullTime
		require.NoError(t, owner.QueryRowContext(ctx, `SELECT match_avoid_dirty_at FROM candidate_profiles WHERE id = 'cp1'`).Scan(&d))
		return d.Valid
	}
	store := matching.NewStore(app)
	status := func(opp string) string {
		var s string
		require.NoError(t, owner.QueryRowContext(ctx, `SELECT status FROM candidate_matches WHERE opportunity_id = $1`, opp).Scan(&s))
		return s
	}
	retired, restored, mark, err := store.ApplyAvoidToMatches(ctx, "c1", nil)
	require.NoError(t, err)
	require.Equal(t, 2, retired)
	require.Zero(t, restored)
	require.True(t, dirty(), "the apply alone does not clear the mark (the gap-fill may still fail)")
	require.NotNil(t, mark)
	require.NoError(t, store.ClearAvoidDirty(ctx, "c1", *mark))
	require.False(t, dirty(), "cleared once the whole rematch succeeded")

	// The fit-rule unretire never brings back what the nudge retired while
	// the country is still avoided.
	res, err := (&matching.Retirer{DB: app}).UnretireListings(ctx, []string{"de_site"}, false)
	require.NoError(t, err)
	require.Zero(t, res.Restored+res.Parked)
	require.Equal(t, "retired", status("de_site"))
	require.Equal(t, "retired", status("de_site"))
	require.Equal(t, "new", status("de_remote"))
	require.Equal(t, "new", status("ke_site"))
	require.Equal(t, "viewed", status("de_viewed"))
	retired, restored, _, err = store.ApplyAvoidToMatches(ctx, "c1", nil)
	require.NoError(t, err)
	require.Zero(t, retired+restored, "idempotent")

	// The fit-rule Retirer retires de_fit in its own right after the nudge.
	_, err = owner.ExecContext(ctx, `UPDATE candidate_matches SET metadata = metadata || '{"retired":{"rules":"v9"}}' WHERE opportunity_id = 'de_fit'`)
	require.NoError(t, err)
	// A stated country (effective list) and an emptied list both restore.
	setAvoid("{DE}")
	retired, restored, _, err = store.ApplyAvoidToMatches(ctx, "c1", func([]string) []string { return nil })
	require.NoError(t, err)
	require.Zero(t, retired)
	require.Equal(t, 1, restored)
	require.Equal(t, "new", status("de_site"))
	require.Equal(t, "retired", status("de_fit"), "a fit-rule retirement is never undone by the nudge")
	var by sql.NullString
	require.NoError(t, owner.QueryRowContext(ctx, `SELECT metadata->>'retired_by' FROM candidate_matches WHERE opportunity_id = 'de_site'`).Scan(&by))
	require.False(t, by.Valid, "the nudge's mark is removed on restore")

	// Weekly budget: with no room left, a recent restore is parked as overflow.
	setAvoid("{DE}")
	_, _, _, err = store.ApplyAvoidToMatches(ctx, "c1", nil)
	require.NoError(t, err)
	require.Equal(t, "retired", status("de_site"))
	_, err = owner.ExecContext(ctx, `INSERT INTO candidate_match_indexes (candidate_id, embedding, weekly_cap) VALUES ('c1', array_fill(0.01, ARRAY[1024])::vector, 2)`)
	require.NoError(t, err)
	setAvoid("{}")
	retired, restored, _, err = store.ApplyAvoidToMatches(ctx, "c1", nil)
	require.NoError(t, err)
	require.Zero(t, restored, "ke_site and de_remote already use the budget of 2")
	require.Equal(t, "overflow", status("de_site"))
}

// A nudge change marks the profile; only a rematch clears it, so a failed
// one is found by the sweep.
func TestFeedback_NudgeChangeMarksTheProfileUntilMatchesFollow(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "de1", country: "DE", location: "Berlin"}, listing{id: "de2", country: "DE", location: "Hamburg"})
	_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('cp1', 'c1')`)
	require.NoError(t, err)
	fs := matching.NewFeedbackStore(app)
	keys, err := fs.DirtyAvoidKeys(ctx, 0, 10)
	require.NoError(t, err)
	require.Empty(t, keys)
	for _, o := range []string{"de1", "de2"} {
		_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "c1", OpportunityID: o, Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLocation})
		require.NoError(t, err)
	}
	keys, err = fs.DirtyAvoidKeys(ctx, time.Hour, 10)
	require.NoError(t, err)
	require.Empty(t, keys, "a fresh change is left to its own rematch")
	keys, err = fs.DirtyAvoidKeys(ctx, 0, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"c1"}, keys)
	_, _, mark, err := matching.NewStore(app).ApplyAvoidToMatches(ctx, "c1", nil)
	require.NoError(t, err)
	keys, err = fs.DirtyAvoidKeys(ctx, 0, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"c1"}, keys, "still marked until the rematch completes")
	// A change after the rematch read the mark keeps its own mark.
	_, err = owner.ExecContext(ctx, `UPDATE candidate_profiles SET match_avoid_dirty_at = now() + interval '1 second' WHERE id = 'cp1'`)
	require.NoError(t, err)
	require.NoError(t, matching.NewStore(app).ClearAvoidDirty(ctx, "c1", *mark))
	keys, err = fs.DirtyAvoidKeys(ctx, -time.Minute, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"c1"}, keys, "a newer change is not cleared by an older rematch")
	_, _, mark, err = matching.NewStore(app).ApplyAvoidToMatches(ctx, "c1", nil)
	require.NoError(t, err)
	require.NoError(t, matching.NewStore(app).ClearAvoidDirty(ctx, "c1", *mark))
	keys, err = fs.DirtyAvoidKeys(ctx, -time.Minute, 10)
	require.NoError(t, err)
	require.Empty(t, keys)
	_, err = fs.ResetAvoid(ctx, "c1")
	require.NoError(t, err)
	keys, err = fs.DirtyAvoidKeys(ctx, 0, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"c1"}, keys, "a reset marks it too")
}

// "Other" text is kept for ReasonTextRetention, then cleared (the vote
// stays); erasure deletes every vote of the candidate and no one else's.
func TestFeedback_ReasonTextRetentionAndErasure(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	insertListings(t, ctx, owner, listing{id: "o1", country: "KE"}, listing{id: "o2", country: "KE"})
	fs := matching.NewFeedbackStore(app)
	for _, c := range []string{"c1", "c2"} {
		for _, o := range []string{"o1", "o2"} {
			_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: c, OpportunityID: o, Vote: matching.VoteNotForMe,
				Reason: matching.ReasonOther, ReasonText: "night shifts"})
			require.NoError(t, err)
		}
	}
	_, err := owner.ExecContext(ctx, `UPDATE candidate_match_feedback SET updated_at = now() - interval '400 days' WHERE opportunity_id = 'o1'`)
	require.NoError(t, err)
	n, err := fs.ClearOldReasonText(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	var texts []string
	rows, err := owner.QueryContext(ctx, `SELECT candidate_id||'/'||opportunity_id||'='||reason_text||'/'||vote FROM candidate_match_feedback ORDER BY 1`)
	require.NoError(t, err)
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		texts = append(texts, s)
	}
	require.NoError(t, rows.Close())
	require.Equal(t, []string{"c1/o1=/not_for_me", "c1/o2=night shifts/not_for_me", "c2/o1=/not_for_me", "c2/o2=night shifts/not_for_me"}, texts)

	erased, err := fs.EraseCandidate(ctx, "c1")
	require.NoError(t, err)
	require.Equal(t, 2, erased)
	var left int
	require.NoError(t, owner.QueryRowContext(ctx, `SELECT count(*) FROM candidate_match_feedback`).Scan(&left))
	require.Equal(t, 2, left, "only c1's votes are erased")
}

// Concurrent wrong-location votes on different listings all count: the
// avoid list update is a compare-and-set on the profile, so a writer that
// loses a race retries from the committed votes instead of overwriting them.
func TestFeedback_ConcurrentWrongLocationVotesAllCount(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	ls := make([]listing, 0, 10)
	for i := 0; i < 10; i++ {
		ls = append(ls, listing{id: fmt.Sprintf("de%02d", i), country: "DE", location: "Berlin"})
	}
	insertListings(t, ctx, owner, ls...)
	_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('cp1', 'c1')`)
	require.NoError(t, err)
	fs := matching.NewFeedbackStore(app)

	run := func(action func(opp string) error) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make(chan error, len(ls))
		for _, l := range ls {
			wg.Add(1)
			go func(opp string) {
				defer wg.Done()
				errs <- action(opp)
			}(l.id)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
	}
	run(func(opp string) error {
		_, err := fs.Put(ctx, matching.FeedbackInput{
			CandidateID: "c1", OpportunityID: opp, Vote: matching.VoteNotForMe, Reason: matching.ReasonWrongLocation,
		})
		return err
	})
	var avoid string
	var until sql.NullTime
	require.NoError(t, owner.QueryRowContext(ctx,
		`SELECT array_to_string(match_avoid_countries, ','), match_avoid_until FROM candidate_profiles WHERE id = 'cp1'`).
		Scan(&avoid, &until))
	require.Equal(t, "DE", avoid)
	require.True(t, until.Valid)

	run(func(opp string) error {
		_, err := fs.Delete(ctx, "c1", opp)
		return err
	})
	require.NoError(t, owner.QueryRowContext(ctx,
		`SELECT array_to_string(match_avoid_countries, ','), match_avoid_until FROM candidate_profiles WHERE id = 'cp1'`).
		Scan(&avoid, &until))
	require.Empty(t, avoid)
	require.False(t, until.Valid)
}

// Concurrent rematches apply the avoid list once: the version compare-and-set
// makes the losers retry, so matches are retired exactly once and untouched
// rows keep their state.
func TestStore_ConcurrentApplyAvoidToMatchesIsIdempotent(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	ls := make([]listing, 0, 7)
	ids := make([]string, 0, 7)
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("de_site_%02d", i)
		ls = append(ls, listing{id: id, country: "DE", location: "Berlin"})
		ids = append(ids, id)
	}
	ls = append(ls, listing{id: "ke_site", country: "KE", location: "Nairobi"})
	ids = append(ids, "ke_site")
	insertListings(t, ctx, owner, ls...)
	insertMatches(t, ctx, owner, "c1", ids...)
	_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, match_avoid_countries, match_avoid_dirty_at)
		VALUES ('cp1', 'c1', '{DE}', now())`)
	require.NoError(t, err)

	store := matching.NewStore(app)
	type result struct {
		retired, restored int
		err               error
	}
	results := make(chan result, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			retired, restored, _, err := store.ApplyAvoidToMatches(ctx, "c1", nil)
			results <- result{retired: retired, restored: restored, err: err}
		}()
	}
	wg.Wait()
	close(results)
	totalRetired, totalRestored := 0, 0
	for res := range results {
		require.NoError(t, res.err)
		totalRetired += res.retired
		totalRestored += res.restored
	}
	require.Equal(t, 6, totalRetired, "each avoided match is retired once across concurrent applies")
	require.Zero(t, totalRestored)

	var retiredDE, newKE int
	require.NoError(t, owner.QueryRowContext(ctx,
		`SELECT count(*) FILTER (WHERE status = 'retired'), count(*) FILTER (WHERE status = 'new')
		   FROM candidate_matches WHERE candidate_id = 'c1' AND opportunity_id LIKE 'de_site_%'`).Scan(&retiredDE, &newKE))
	require.Equal(t, 6, retiredDE)
	require.Zero(t, newKE)
	var keStatus string
	require.NoError(t, owner.QueryRowContext(ctx,
		`SELECT status FROM candidate_matches WHERE candidate_id = 'c1' AND opportunity_id = 'ke_site'`).Scan(&keStatus))
	require.Equal(t, "new", keStatus)
}

// Concurrent expiry sweeps clear each lapsed nudge once: the conditional
// update rechecks the expiry predicate, so no key is returned twice and no
// freshly renewed nudge is cleared.
func TestFeedback_ConcurrentExpireAvoidClearsEachNudgeOnce(t *testing.T) {
	owner, app, ctx := feedbackDBs(t)
	keys := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("cp%d", i)
		key := fmt.Sprintf("c%d", i)
		keys = append(keys, key)
		_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles
			(id, profile_id, match_avoid_countries, match_avoid_until)
			VALUES ($1, $2, '{DE}', now() - interval '1 minute')`, id, key)
		require.NoError(t, err)
	}
	fs := matching.NewFeedbackStore(app)
	results := make(chan []string, 3)
	errs := make(chan error, 3)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := fs.ExpireAvoid(ctx, 10)
			errs <- err
			results <- got
		}()
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		require.NoError(t, err)
	}
	seen := map[string]int{}
	for got := range results {
		for _, k := range got {
			seen[k]++
		}
	}
	require.Len(t, seen, len(keys))
	for _, k := range keys {
		require.Equal(t, 1, seen[k], "key %s should be expired by exactly one sweep", k)
	}
	var remaining int
	require.NoError(t, owner.QueryRowContext(ctx, `SELECT count(*) FROM candidate_profiles
		WHERE cardinality(match_avoid_countries) > 0 OR match_avoid_until IS NOT NULL`).Scan(&remaining))
	require.Zero(t, remaining)
}
