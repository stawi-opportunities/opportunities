//go:build integration

package matching_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type staticProfiles map[string]*matching.SeekerProfile

func (m staticProfiles) SeekerProfiles(_ context.Context, ids []string) (map[string]*matching.SeekerProfile, error) {
	out := map[string]*matching.SeekerProfile{}
	for _, id := range ids {
		if p, ok := m[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

type facts struct{ db *sql.DB }

func (f facts) OpportunityFacts(ctx context.Context, id string) (matching.JobFacts, bool, error) {
	return matching.NewKNN(f.db).OpportunityFacts(ctx, id)
}

const retireOpp = "ret_opp"

// retireFixture seeds one Kenyan on-site listing (embedding e0) and a spread
// of 'new' matches. Returned map: candidate -> what it is meant to prove.
type retireFixture struct {
	db  *sql.DB
	ctx context.Context
	r   *matching.Retirer
}

func seedRetireOpp(t *testing.T, ctx context.Context, db *sql.DB, id string) {
	t.Helper()
	vec := "'[1" + strings.Repeat(",0", 1023) + "]'"
	_, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, embedding, country)
		VALUES ($1::text, $1::text, 'job', 'Registered Nurse', 'https://x.test/'||$1::text, 'active', false, %s::vector, 'KE')`, vec), id)
	require.NoError(t, err)
}

func newRetireFixture(t *testing.T) *retireFixture {
	t.Helper()
	db, ctx := setupStoreDB(t)
	seedRetireOpp(t, ctx, db, retireOpp)
	idx := matching.NewIndexStore(db)
	near, far := unitVec(1024, 0), unitVec(1024, 1)
	profiles := staticProfiles{}
	add := func(id string, emb []float32, p *matching.SeekerProfile, status string, mut string) {
		require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{
			CandidateID: id, Embedding: emb, MinScore: 0.1, DailyCap: 25, WeeklyCap: 100,
			Kinds: []string{"job"}, Enabled: true,
		}))
		if p != nil {
			profiles[id] = p
		}
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
			VALUES ('m-'||$1::text, $1, $2, $3, 0.9)`, id, retireOpp, status)
		require.NoError(t, err)
		if mut != "" {
			_, err = db.ExecContext(ctx, `UPDATE candidate_matches SET `+mut+` WHERE candidate_id = $1`, id)
			require.NoError(t, err)
		}
	}
	local := func() *matching.SeekerProfile {
		return &matching.SeekerProfile{HomeCountry: "KE", Titles: []string{"Nurse"}}
	}
	abroad := func() *matching.SeekerProfile {
		return &matching.SeekerProfile{HomeCountry: "GB", Titles: []string{"Nurse"}}
	}

	add("fit", near, local(), "new", "")
	add("misfit_location", near, abroad(), "new", "")
	add("misfit_semantic", far, local(), "new", "")
	add("misfit_noprofile", far, nil, "new", "")                               // fit rules cannot run
	add("misfit_dismissed", near, abroad(), "dismissed", "dismissed_at=now()") // acted on
	add("misfit_applied", near, abroad(), "applied", "applied_at=now()")
	add("misfit_viewed_status", near, abroad(), "viewed", "viewed_at=now()")
	add("misfit_viewed_at", near, abroad(), "new", "viewed_at=now()") // opened, status not flipped
	add("misfit_overflow", near, abroad(), "overflow", "")
	return &retireFixture{db: db, ctx: ctx, r: &matching.Retirer{DB: db, Facts: facts{db}, Seekers: profiles}}
}

func (f *retireFixture) status(t *testing.T, cand string) string {
	t.Helper()
	var s string
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT status FROM candidate_matches WHERE candidate_id=$1`, cand).Scan(&s))
	return s
}

func (f *retireFixture) statuses(t *testing.T) map[string]string {
	t.Helper()
	rows, err := f.db.QueryContext(f.ctx, `SELECT candidate_id, status FROM candidate_matches`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var c, s string
		require.NoError(t, rows.Scan(&c, &s))
		out[c] = s
	}
	return out
}

func TestRetirer_RetiresOnlyUntouchedMisfitsAndRecordsWhy(t *testing.T) {
	f := newRetireFixture(t)
	before := f.statuses(t)

	res, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	require.Equal(t, 4, res.Evaluated, "only untouched 'new' rows are evaluated")
	require.Equal(t, 2, res.Retired)
	require.False(t, res.CapHit)

	after := f.statuses(t)
	for cand, st := range before {
		want := st
		if cand == "misfit_location" || cand == "misfit_semantic" {
			want = "retired"
		}
		require.Equal(t, want, after[cand], cand)
	}
	require.Equal(t, "new", after["fit"], "a fitting match is untouched")
	require.Equal(t, "new", after["misfit_noprofile"], "no seeker profile: never retired")
	require.Equal(t, "new", after["misfit_viewed_at"], "a viewed row is left alone")

	var raw []byte
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT metadata->'retired' FROM candidate_matches WHERE candidate_id='misfit_location'`).Scan(&raw))
	var md map[string]any
	require.NoError(t, json.Unmarshal(raw, &md))
	require.Equal(t, "location", md["reason"])
	require.Equal(t, matching.RetireRuleVersion, md["rule"])
	require.InDelta(t, 0.9, md["score_before"], 1e-9)
	require.NotEmpty(t, md["at"])
	require.Contains(t, md, "calibration")
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT metadata->'retired'->>'reason' FROM candidate_matches WHERE candidate_id='misfit_semantic'`).Scan(&raw))
	require.Equal(t, `semantic`, strings.Trim(string(raw), `"`))

	// Idempotent: nothing left to retire.
	res, err = f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	require.Zero(t, res.Retired)
}

func TestRetirer_BelowFloorWithTitleSignal(t *testing.T) {
	f := newRetireFixture(t)
	f.r.Titles = fixedTitles{sims: map[string]float64{"Nurse": 0.76}} // fits, but only 0.64
	res, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	require.Equal(t, "retired", f.status(t, "fit"))
	require.GreaterOrEqual(t, res.Retired, 3)
	var reason string
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT metadata->'retired'->>'reason' FROM candidate_matches WHERE candidate_id='fit'`).Scan(&reason))
	require.Equal(t, "below_floor", reason)
}

func TestRetirer_TitleScorerDownNeverRetiresOnScoreAlone(t *testing.T) {
	f := newRetireFixture(t)
	f.r.Titles = fixedTitles{err: fmt.Errorf("embedder down")}
	_, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	require.Equal(t, "new", f.status(t, "fit"))
	require.Equal(t, "retired", f.status(t, "misfit_location"), "hard rule blocks still retire")
}

func TestRetirer_DryRunChangesNothing(t *testing.T) {
	f := newRetireFixture(t)
	before := f.statuses(t)
	res, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{DryRun: true, Max: 100})
	require.NoError(t, err)
	require.Equal(t, 2, res.WouldRetire)
	require.Zero(t, res.Retired)
	require.Equal(t, before, f.statuses(t))
	var n int
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM candidate_matches WHERE metadata ? 'retired'`).Scan(&n))
	require.Zero(t, n)
}

func TestRetirer_CapHonoured(t *testing.T) {
	f := newRetireFixture(t)
	res, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 1})
	require.NoError(t, err)
	require.Equal(t, 1, res.Retired)
	require.True(t, res.CapHit, "one more was eligible")
	retired := 0
	for _, s := range f.statuses(t) {
		if s == "retired" {
			retired++
		}
	}
	require.Equal(t, 1, retired)

	// Resuming finishes the listing.
	res, err = f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 1})
	require.NoError(t, err)
	require.Equal(t, 1, res.Retired)
	require.False(t, res.CapHit)
}

func TestRetirer_NoAlertsOrEventsAndBudgetsUntouched(t *testing.T) {
	f := newRetireFixture(t)
	count := func(table string) int {
		var n int
		require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM `+table).Scan(&n))
		return n
	}
	tables := []string{"candidate_match_events", "match_run_events", "match_alert_outbox", "match_notification_receipts"}
	before := map[string]int{}
	for _, tb := range tables {
		before[tb] = count(tb)
	}
	rowsBefore := count("candidate_matches")
	_, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	for _, tb := range tables {
		require.Equal(t, before[tb], count(tb), tb+" must not change")
	}
	require.Equal(t, rowsBefore, count("candidate_matches"), "retire never inserts")
}

func TestRetirer_SkipsListingWithoutFacts(t *testing.T) {
	f := newRetireFixture(t)
	res, err := f.r.RetireListing(f.ctx, "no_such_listing", matching.RetireOptions{Max: 10})
	require.NoError(t, err)
	require.Equal(t, "no_facts", res.Skipped)
}

func TestRetirer_UnretireRestoresAndKeepsAudit(t *testing.T) {
	f := newRetireFixture(t)
	_, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)

	n, err := f.r.UnretireListings(f.ctx, []string{retireOpp}, true)
	require.NoError(t, err)
	require.Equal(t, matching.UnretireResult{Restored: 2}, n)
	require.Equal(t, "retired", f.status(t, "misfit_location"), "dry run restores nothing")

	n, err = f.r.UnretireListings(f.ctx, []string{retireOpp, "other"}, false)
	require.NoError(t, err)
	require.Equal(t, matching.UnretireResult{Restored: 2}, n)
	require.Equal(t, "new", f.status(t, "misfit_location"))
	require.Equal(t, "dismissed", f.status(t, "misfit_dismissed"), "only retired rows are restored")
	var has bool
	var was string
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT metadata ? 'retired', metadata->'unretired'->'was'->>'reason'
		FROM candidate_matches WHERE candidate_id='misfit_location'`).Scan(&has, &was))
	require.False(t, has)
	require.Equal(t, "location", was)
}

// Replay/refresh and non-fit-gated upserts never revive a retired row, so a
// retire pass is not undone in the same sweep; the fit-gated live upsert does
// (the candidate's CV or preferences changed), keeping the audit trail.
func TestRetired_RevivalOnlyByFitGatedUpsert(t *testing.T) {
	f := newRetireFixture(t)
	_, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	s := matching.NewStore(f.db)
	m := matching.Match{MatchID: "again", CandidateID: "misfit_location", OpportunityID: retireOpp,
		Status: matching.StatusNew, Score: 0.99}
	require.NoError(t, s.UpsertMatches(f.ctx, []matching.Match{m}))
	require.NoError(t, s.RefreshMatches(f.ctx, []matching.Match{m}))
	require.Equal(t, "retired", f.status(t, "misfit_location"))
	var sc float64
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT score FROM candidate_matches WHERE candidate_id='misfit_location'`).Scan(&sc))
	require.InDelta(t, 0.9, sc, 1e-9)

	// An overflow (over-cap) write does not revive either.
	over := m
	over.Status = matching.StatusOverflow
	require.NoError(t, s.UpsertMatchesReviving(f.ctx, []matching.Match{over}))
	require.Equal(t, "retired", f.status(t, "misfit_location"))

	require.NoError(t, s.UpsertMatchesReviving(f.ctx, []matching.Match{m}))
	require.Equal(t, "new", f.status(t, "misfit_location"))
	var retiredReason, revivedWas string
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT metadata->'retired'->>'reason', metadata->'revived'->>'was_score'
		FROM candidate_matches WHERE candidate_id='misfit_location'`).Scan(&retiredReason, &revivedWas))
	require.Equal(t, "location", retiredReason, "metadata.retired is kept")
	require.Equal(t, "0.9", revivedWas)
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT score FROM candidate_matches WHERE candidate_id='misfit_location'`).Scan(&sc))
	require.InDelta(t, 0.99, sc, 1e-9)

	// Other statuses are not affected by the revive path.
	d := matching.Match{MatchID: "x", CandidateID: "misfit_dismissed", OpportunityID: retireOpp, Status: matching.StatusNew, Score: 0.99}
	require.NoError(t, s.UpsertMatchesReviving(f.ctx, []matching.Match{d}))
	require.Equal(t, "dismissed", f.status(t, "misfit_dismissed"))
}

// With no title scorer the score is semantic-only and can undershoot: a
// below-floor score alone must not retire (hard blocks still do).
func TestRetirer_NilTitleScorerNeverRetiresOnScoreAlone(t *testing.T) {
	f := newRetireFixture(t)
	// A candidate whose embedding sits at cosine 0.5 to the listing: not
	// blocked by the semantic floor (0.40) but fit ~0.45 < 0.70 on semantic alone.
	half := make([]float32, 1024)
	half[0], half[1] = 0.5, 0.8660254
	require.NoError(t, matching.NewIndexStore(f.db).Upsert(f.ctx, matching.CandidateIndex{
		CandidateID: "mid", Embedding: half, MinScore: 0.1, DailyCap: 25, WeeklyCap: 100, Kinds: []string{"job"}, Enabled: true}))
	_, err := f.db.ExecContext(f.ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		VALUES ('m-mid', 'mid', $1, 'new', 0.9)`, retireOpp)
	require.NoError(t, err)
	f.r.Seekers.(staticProfiles)["mid"] = &matching.SeekerProfile{HomeCountry: "KE", Titles: []string{"Nurse"}}

	f.r.Titles = nil
	_, err = f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	require.Equal(t, "new", f.status(t, "mid"), "no scorer: not judged on a semantic-only score")
	require.Equal(t, "retired", f.status(t, "misfit_location"))
}

// A row the candidate touched after it was retired (race with the pass) is
// never restored.
func TestRetirer_UnretireSkipsTouchedRows(t *testing.T) {
	f := newRetireFixture(t)
	_, err := f.r.RetireListing(f.ctx, retireOpp, matching.RetireOptions{Max: 100})
	require.NoError(t, err)
	_, err = f.db.ExecContext(f.ctx, `UPDATE candidate_matches SET viewed_at = now() WHERE candidate_id='misfit_location'`)
	require.NoError(t, err)
	n, err := f.r.UnretireListings(f.ctx, []string{retireOpp}, false)
	require.NoError(t, err)
	require.Equal(t, 1, n.Restored)
	require.Equal(t, "retired", f.status(t, "misfit_location"))
}

// A restore is re-checked against the weekly budget: matches beyond it are
// parked as overflow, best scores restored first; old rows are outside the window.
func TestRetirer_UnretireRespectsWeeklyBudget(t *testing.T) {
	db, ctx := setupStoreDB(t)
	idx := matching.NewIndexStore(db)
	require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{CandidateID: "capc", Embedding: unitVec(1024, 0),
		MinScore: 0.1, DailyCap: 25, WeeklyCap: 2, Kinds: []string{"job"}, Enabled: true}))
	ins := func(id, opp, status string, score float64, age string) {
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score, created_at, metadata)
			VALUES ($1, 'capc', $2, $3, $4, now() - $5::interval, '{"retired":{"reason":"location"}}')`, id, opp, status, score, age)
		require.NoError(t, err)
	}
	ins("used", "u1", "new", 0.8, "1 day") // 1 of the 2 weekly slots used
	ins("r1", "L1", "retired", 0.9, "2 days")
	ins("r2", "L2", "retired", 0.8, "2 days")
	ins("r3", "L3", "retired", 0.7, "2 days")
	ins("old", "L4", "retired", 0.6, "30 days") // outside the weekly window

	r := &matching.Retirer{DB: db}
	dry, err := r.UnretireListings(ctx, []string{"L1", "L2", "L3", "L4"}, true)
	require.NoError(t, err)
	require.Equal(t, matching.UnretireResult{Restored: 2, Parked: 2}, dry)

	got, err := r.UnretireListings(ctx, []string{"L1", "L2", "L3", "L4"}, false)
	require.NoError(t, err)
	require.Equal(t, matching.UnretireResult{Restored: 2, Parked: 2}, got)
	st := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT match_id, status FROM candidate_matches`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, s string
		require.NoError(t, rows.Scan(&id, &s))
		st[id] = s
	}
	require.Equal(t, map[string]string{"used": "new", "r1": "new", "r2": "overflow", "r3": "overflow", "old": "new"}, st)
}

// Every candidate-facing read treats 'retired' like it is not there.
func TestRetired_ExcludedFromCandidateReads(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewStore(db)
	base := time.Now().UTC().Add(-time.Hour)
	cand := "cand-ret"
	for _, id := range []string{"keep", "gone"} {
		seedShortlistOpp(t, ctx, db, id, false)
	}
	seedShortlistMatch(t, ctx, db, cand, "keep", "new", 0.80, nil, base)
	seedShortlistMatch(t, ctx, db, cand, "gone", "retired", 0.95, nil, base)

	t.Run("ListByCandidate even when asked for retired", func(t *testing.T) {
		for _, st := range [][]matching.MatchStatus{nil, {matching.StatusRetired}, {matching.StatusNew, matching.StatusRetired}} {
			page, err := s.ListByCandidate(ctx, matching.ListByCandidateParams{CandidateID: cand, Statuses: st})
			require.NoError(t, err)
			for _, it := range page.Items {
				require.NotEqual(t, "gone", it.OpportunityID, "statuses=%v", st)
			}
		}
		page, err := s.ListByCandidate(ctx, matching.ListByCandidateParams{CandidateID: cand, Statuses: []matching.MatchStatus{matching.StatusRetired}})
		require.NoError(t, err)
		require.Empty(t, page.Items, "asking only for retired must not widen to the default set")
	})
	t.Run("digest", func(t *testing.T) {
		got, err := s.ListTopMatchesForDigest(ctx, cand, 10)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "keep", got[0].OpportunityID)
	})
	t.Run("unseen digest", func(t *testing.T) {
		got, err := s.ListTopUnseenMatchesForDigest(ctx, cand, "email", 0.70, 10)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "keep", got[0].OpportunityID)
	})
	t.Run("weekly count", func(t *testing.T) {
		n, err := s.CountNonOverflowThisWeek(ctx, cand)
		require.NoError(t, err)
		require.Equal(t, 1, n, "a retired match must not use the weekly budget")
	})
	t.Run("subscription summary", func(t *testing.T) {
		q, d, err := s.SubscriptionSummary(ctx, cand, matching.ReadyFilter{})
		require.NoError(t, err)
		require.Equal(t, 1, q)
		require.Zero(t, d)
	})
	t.Run("feed", func(t *testing.T) {
		for _, filter := range []matching.FeedFilter{matching.FilterMatches, matching.FilterAll} {
			page, err := s.ListOpportunitiesForCandidate(ctx, matching.ListOpportunitiesParams{CandidateID: cand, Filter: filter})
			require.NoError(t, err)
			var ids []string
			for _, it := range page.Items {
				ids = append(ids, it.OpportunityID)
			}
			require.Equal(t, []string{"keep"}, ids, string(filter))
		}
	})
	t.Run("free shortlist takes no slot and is not counted locked", func(t *testing.T) {
		got, err := s.FreeShortlist(ctx, cand, 3, 6, 0)
		require.NoError(t, err)
		require.Equal(t, []string{"keep"}, got.Unlocked)
		require.Zero(t, got.LockedCount)
	})
}
