//go:build integration

package matching_test

import (
	"context"
	"database/sql"
	"errors"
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

	digest, err := store.ListTopUnseenMatchesForDigest(ctx, "c1", "email", 3)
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

	// Supply gaps: c1 has o2, o3 left on the shortlist (thin), c2 none (empty).
	for _, row := range []struct{ id, pid, title, countries string }{
		{"cp1", "c1", "Senior Accountant", "Kenya"},
		{"cp2", "c2", "Accountant (Audit)", "KE"},
	} {
		_, err := owner.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, target_job_title, preferred_countries) VALUES ($1, $2, $3, $4)`,
			row.id, row.pid, row.title, row.countries)
		require.NoError(t, err)
		_, err = owner.ExecContext(ctx, `INSERT INTO candidate_match_indexes (candidate_id, embedding) VALUES ($1, array_fill(0.01, ARRAY[1024])::vector)`, row.pid)
		require.NoError(t, err)
	}
	gaps, err := matching.SupplyGaps(ctx, app, matching.SupplyGapOptions{Floor: 0.5, Thin: 3})
	require.NoError(t, err)
	require.Equal(t, []matching.SupplyGap{{Occupation: "accountant", Country: "KE", Seekers: 2, Empty: 1, Thin: 1, GapShare: 1}}, gaps)
}

// Two wrong-location votes cast at the same moment still add up (the
// per-candidate lock), and the nudge expires with its votes.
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
