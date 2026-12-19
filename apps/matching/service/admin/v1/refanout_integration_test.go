//go:build integration

package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

const testAdminSecret = "refanout-test-secret-0123456789abcdef"

type recordingPublisher struct {
	mu   sync.Mutex
	jobs []eventsv1.OpportunityFanOutV1
	// failOn makes the publish of this opportunity fail.
	failOn string
}

func (r *recordingPublisher) PublishFanOut(_ context.Context, j eventsv1.OpportunityFanOutV1) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j.OpportunityID == r.failOn {
		return fmt.Errorf("queue down")
	}
	r.jobs = append(r.jobs, j)
	return nil
}

func (r *recordingPublisher) ids() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.jobs))
	for _, j := range r.jobs {
		out = append(out, j.OpportunityID)
	}
	return out
}

type seed struct {
	id, kind, status string
	hidden           bool
	embedded         bool
	deadline         *time.Time
	postedAt         time.Time
	lastSeen         time.Time
}

func insertOpp(t *testing.T, db *sql.DB, s seed) {
	t.Helper()
	vec := "NULL"
	if s.embedded {
		vec = "'[" + strings.Repeat("0,", 1023) + "1]'"
	}
	_, err := db.Exec(fmt.Sprintf(`
		INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at, status, hidden,
		                           embedding, country, deadline, last_seen_at)
		VALUES ($1::varchar(20), $1::text, $2, 'Title '||$1::text, 'https://example.test/'||$1::text, $3, $4, $5, %s::vector, 'KE', $6, $7)`, vec),
		s.id, s.kind, s.postedAt, s.status, s.hidden, s.deadline, s.lastSeen)
	require.NoError(t, err)
}

func setup(t *testing.T) (http.Handler, *recordingPublisher, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)

	now := time.Now().UTC()
	past, future := now.Add(-time.Hour), now.Add(48*time.Hour)
	old := now.Add(-90 * 24 * time.Hour)
	// Date-only deadlines: open through their day, closed the day after.
	today := now.Truncate(24 * time.Hour)
	yesterday := today.Add(-24 * time.Hour)
	for _, s := range []seed{
		{id: "o1", kind: "job", status: "active", embedded: true, deadline: &today, postedAt: now, lastSeen: now},
		{id: "o2", kind: "job", status: "active", embedded: true, deadline: &future, postedAt: now, lastSeen: now},
		{id: "o3", kind: "scholarship", status: "active", embedded: true, postedAt: now, lastSeen: now},
		{id: "o4", kind: "job", status: "active", embedded: true, postedAt: old, lastSeen: old},
		{id: "x_hidden", kind: "job", status: "active", hidden: true, embedded: true, postedAt: now, lastSeen: now},
		{id: "x_expired", kind: "job", status: "active", embedded: true, deadline: &past, postedAt: now, lastSeen: now},
		{id: "x_yesterday", kind: "job", status: "active", embedded: true, deadline: &yesterday, postedAt: now, lastSeen: now},
		{id: "x_unembedded", kind: "job", status: "active", postedAt: now, lastSeen: now},
		{id: "x_closed", kind: "job", status: "closed", embedded: true, postedAt: now, lastSeen: now},
	} {
		insertOpp(t, db, s)
	}
	pub := &recordingPublisher{}
	h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{SharedSecret: testAdminSecret},
		RefanOutHandler(RefanOutDeps{Lister: matching.NewKNN(db), Publisher: pub, MaxBatch: 2, RatePerSec: 1000}))
	return h, pub, db
}

func call(t *testing.T, h http.Handler, query string, token string) (int, refanOutResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/_admin/matches/refanout?"+query, nil)
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var resp refanOutResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec.Code, resp
}

func TestRefanOut_RequiresAdminAuth(t *testing.T) {
	h, pub, _ := setup(t)
	code, _ := call(t, h, "", "")
	require.Equal(t, http.StatusUnauthorized, code, "no credentials")
	code, _ = call(t, h, "", "nope-nope-nope-nope-nope-nope-0000")
	require.Equal(t, http.StatusForbidden, code, "wrong secret")
	require.Empty(t, pub.ids(), "unauthenticated calls must publish nothing")
}

func TestRefanOut_PublishesOnlyLiveListingsAndPaginates(t *testing.T) {
	h, pub, _ := setup(t)

	// MaxBatch=2 clamps the page: o1,o2 then o3,o4 then done.
	code, r1 := call(t, h, "limit=100", testAdminSecret)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, 2, r1.Published)
	require.False(t, r1.Done)
	require.Equal(t, "o2", r1.NextAfterID)

	_, r2 := call(t, h, "after_id="+r1.NextAfterID, testAdminSecret)
	require.Equal(t, 2, r2.Published)
	require.Equal(t, "o4", r2.NextAfterID)
	require.False(t, r2.Done, "a full page may have more")

	_, r3 := call(t, h, "after_id="+r2.NextAfterID, testAdminSecret)
	require.Zero(t, r3.Published)
	require.True(t, r3.Done)

	require.Equal(t, []string{"o1", "o2", "o3", "o4"}, pub.ids(),
		"hidden, expired, unembedded and closed listings must not be re-fanned")
	for _, j := range pub.jobs {
		require.True(t, j.Replay, "re-fan events are replays")
		require.Len(t, j.Embedding, 1024)
		require.InDelta(t, 1.0, j.Embedding[1023], 1e-6)
		require.Equal(t, "KE", j.Country)
	}
}

func TestRefanOut_Filters(t *testing.T) {
	h, pub, _ := setup(t)

	_, r := call(t, h, "kind=scholarship", testAdminSecret)
	require.Equal(t, 1, r.Published)
	require.True(t, r.Done)
	require.Equal(t, []string{"o3"}, pub.ids())

	pub.jobs = nil
	_, r = call(t, h, "seen_since="+time.Now().Add(-24*time.Hour).UTC().Format(time.RFC3339)+"&limit=2", testAdminSecret)
	require.Equal(t, []string{"o1", "o2"}, pub.ids())
	pub.jobs = nil
	_, r = call(t, h, "posted_since="+time.Now().Add(-24*time.Hour).UTC().Format("2006-01-02")+"&after_id=o2", testAdminSecret)
	require.Equal(t, []string{"o3"}, pub.ids(), "o4 was posted 90 days ago")
	require.True(t, r.Done)
}

func TestRefanOut_DryRunPublishesNothingAndBadInputRejected(t *testing.T) {
	h, pub, _ := setup(t)
	_, r := call(t, h, "dry_run=true", testAdminSecret)
	require.True(t, r.DryRun)
	require.Equal(t, 2, r.Scanned)
	require.Zero(t, r.Published)
	require.Empty(t, pub.ids())

	for _, q := range []string{"limit=abc", "limit=0", "posted_since=yesterday", "seen_since=1/2/3"} {
		code, _ := call(t, h, q, testAdminSecret)
		require.Equal(t, http.StatusBadRequest, code, q)
	}
}

func TestRefanOut_PublishFailureStopsWithResumableCursor(t *testing.T) {
	h, pub, _ := setup(t)
	pub.failOn = "o2"
	code, r := call(t, h, "", testAdminSecret)
	require.Equal(t, http.StatusBadGateway, code)
	require.False(t, r.OK)
	require.Equal(t, 1, r.Published)
	require.Equal(t, "o1", r.NextAfterID, "resume from the last listing actually published")

	pub.failOn = ""
	_, r = call(t, h, "after_id="+r.NextAfterID, testAdminSecret)
	require.Equal(t, 2, r.Published)
	require.Equal(t, []string{"o1", "o2", "o3"}, pub.ids())
}

func TestRefanOut_CancelMidBatchStopsWithCursor(t *testing.T) {
	_, pub, db := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cp := &cancelAfterFirst{recordingPublisher: pub, cancel: cancel}
	h := RefanOutHandler(RefanOutDeps{Lister: matching.NewKNN(db), Publisher: cp, MaxBatch: 10, RatePerSec: 1000})
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var r refanOutResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &r))
	require.True(t, r.Cancelled)
	require.False(t, r.Done)
	require.Equal(t, 1, r.Published)
	require.Equal(t, "o1", r.NextAfterID)
	require.Equal(t, []string{"o1"}, pub.ids())
}

type cancelAfterFirst struct {
	*recordingPublisher
	cancel context.CancelFunc
}

func (c *cancelAfterFirst) PublishFanOut(ctx context.Context, j eventsv1.OpportunityFanOutV1) error {
	err := c.recordingPublisher.PublishFanOut(ctx, j)
	c.cancel()
	return err
}

type fixedSeekers map[string]*matching.SeekerProfile

func (f fixedSeekers) SeekerProfiles(_ context.Context, ids []string) (map[string]*matching.SeekerProfile, error) {
	out := map[string]*matching.SeekerProfile{}
	for _, id := range ids {
		if p, ok := f[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

// setupRetire seeds o1..o4 (listings in KE) and, on each, a 'new' match for a
// Kenyan seeker (fits), one for a British seeker (no longer fits) and one for
// a candidate with no seeker profile.
func setupRetire(t *testing.T, perCall int, tweak ...func(*RefanOutDeps)) (http.Handler, *recordingPublisher, *sql.DB) {
	t.Helper()
	_, pub, db := setup(t)
	ctx := context.Background()
	vec := make([]float32, 1024)
	vec[1023] = 1
	idx := matching.NewIndexStore(db)
	for _, c := range []string{"fit", "misfit", "noprofile"} {
		require.NoError(t, idx.Upsert(ctx, matching.CandidateIndex{CandidateID: c, Embedding: vec, MinScore: 0.1,
			DailyCap: 25, WeeklyCap: 100, Kinds: []string{"job"}, Enabled: true}))
		for _, o := range []string{"o1", "o2", "o3", "o4"} {
			_, err := db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
				VALUES ($1, $2, $3, 'new', 0.9)`, c+"-"+o, c, o)
			require.NoError(t, err)
		}
	}
	retirer := &matching.Retirer{DB: db, Facts: matching.NewKNN(db), Seekers: fixedSeekers{
		"fit":     {HomeCountry: "KE", Titles: []string{"Nurse"}},
		"misfit":  {HomeCountry: "GB", Titles: []string{"Nurse"}},
		"misfit2": {HomeCountry: "GB", Titles: []string{"Nurse"}},
	}}
	deps := RefanOutDeps{Lister: matching.NewKNN(db), Publisher: pub, MaxBatch: 100, RatePerSec: 1000,
		Retirer: retirer, MaxRetireBatch: 2, MaxRetirePerCall: perCall}
	for _, f := range tweak {
		f(&deps)
	}
	h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{SharedSecret: testAdminSecret}, RefanOutHandler(deps))
	return h, pub, db
}

func statusCount(t *testing.T, db *sql.DB, status string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM candidate_matches WHERE status=$1`, status).Scan(&n))
	return n
}

func TestRefanOut_RetireDryRunThenApplyThenUnretire(t *testing.T) {
	h, pub, db := setupRetire(t, 1000)

	// Dry run: reports, changes nothing, publishes nothing.
	code, r := call(t, h, "retire=true&kind=job&dry_run=true", testAdminSecret)
	require.Equal(t, http.StatusOK, code)
	require.True(t, r.Retire)
	require.Equal(t, 2, r.Scanned, "retire pages are clamped to MaxRetireBatch")
	require.Equal(t, 6, r.Evaluated)
	require.Equal(t, 2, r.WouldRetire, "one misfit per listing, two listings")
	require.Zero(t, r.Retired)
	require.Len(t, r.PerListing, 2)
	require.Equal(t, 1, r.PerListing[0].WouldRetire)
	require.Zero(t, statusCount(t, db, "retired"))

	// Apply over the whole catalogue by following the cursor.
	var total int
	after := ""
	for i := 0; i < 5; i++ {
		_, r = call(t, h, "retire=true&kind=job&after_id="+after, testAdminSecret)
		total += r.Retired
		if r.Done {
			break
		}
		after = r.NextAfterID
	}
	require.Equal(t, 3, total, "o3 is a scholarship: out of scope of kind=job")
	require.Equal(t, 3, statusCount(t, db, "retired"))
	require.Equal(t, 9, statusCount(t, db, "new"), "fit, no-profile and out-of-kind matches stay")
	require.Empty(t, pub.ids(), "retire publishes no fan-out event, so nobody is alerted")
	var who string
	require.NoError(t, db.QueryRow(`SELECT DISTINCT candidate_id FROM candidate_matches WHERE status='retired'`).Scan(&who))
	require.Equal(t, "misfit", who)

	// Unretire: dry then real, page by page.
	_, r = call(t, h, "unretire=true&dry_run=true", testAdminSecret)
	require.Equal(t, 2, r.WouldUnretire)
	require.Zero(t, r.WouldPark)
	require.Equal(t, 3, statusCount(t, db, "retired"))
	after = ""
	total = 0
	for i := 0; i < 5; i++ {
		_, r = call(t, h, "unretire=true&after_id="+after, testAdminSecret)
		total += r.Unretired
		if r.Done {
			break
		}
		after = r.NextAfterID
	}
	require.Equal(t, 3, total)
	require.Zero(t, statusCount(t, db, "retired"))
}

func TestRefanOut_RetireCapStopsAndResumes(t *testing.T) {
	h, _, db := setupRetire(t, 1)
	_, r := call(t, h, "retire=true&kind=job", testAdminSecret)
	require.True(t, r.CapHit, "the breaker must be reported")
	require.Equal(t, 1, r.Retired)
	require.False(t, r.Done)
	require.Equal(t, 1, statusCount(t, db, "retired"))
	require.Equal(t, "o1", r.NextAfterID, "o1 finished within the cap; the next listing was not started")

	// A dry run honours the same breaker.
	_, d := call(t, h, "retire=true&kind=job&dry_run=true&after_id="+r.NextAfterID, testAdminSecret)
	require.True(t, d.CapHit)
	require.Equal(t, 1, d.WouldRetire)
}

func TestRefanOut_RetireValidation(t *testing.T) {
	h, _, _ := setupRetire(t, 10)
	code, _ := call(t, h, "retire=true&unretire=true&kind=job", testAdminSecret)
	require.Equal(t, http.StatusBadRequest, code)
	code, _ = call(t, h, "retire=true", testAdminSecret)
	require.Equal(t, http.StatusBadRequest, code, "retire needs an explicit kind")

	plain, _, _ := setup(t) // no Retirer wired
	code, _ = call(t, plain, "retire=true&kind=job", testAdminSecret)
	require.Equal(t, http.StatusNotImplemented, code)
	code, _ = call(t, plain, "unretire=true", testAdminSecret)
	require.Equal(t, http.StatusNotImplemented, code)
}

// A dry run retires nothing, so a listing that alone exceeds the breaker must
// not be re-run forever: the cursor moves past it and the count is flagged.
func TestRefanOut_RetireDryRunCapInsideOneListingAdvances(t *testing.T) {
	h, _, db := setupRetire(t, 1)
	// A second misfit on o1 so o1 alone has two eligible matches.
	vec := make([]float32, 1024)
	vec[1023] = 1
	require.NoError(t, matching.NewIndexStore(db).Upsert(context.Background(), matching.CandidateIndex{
		CandidateID: "misfit2", Embedding: vec, MinScore: 0.1, DailyCap: 25, WeeklyCap: 100, Kinds: []string{"job"}, Enabled: true}))
	_, err := db.Exec(`INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		VALUES ('extra', 'misfit2', 'o1', 'new', 0.9)`)
	require.NoError(t, err)

	_, r := call(t, h, "retire=true&kind=job&dry_run=true", testAdminSecret)
	require.True(t, r.CapHit)
	require.True(t, r.Truncated, "o1 was cut short")
	require.Equal(t, "o1", r.NextAfterID, "the cursor moves past the truncated listing")
	_, r2 := call(t, h, "retire=true&kind=job&dry_run=true&after_id="+r.NextAfterID, testAdminSecret)
	require.NotEqual(t, "o1", r2.NextAfterID)
	require.Positive(t, r2.WouldRetire, "the next call makes progress")
}

func TestRefanOut_RetireTimeBudgetStopsBetweenListings(t *testing.T) {
	h, _, _ := setupRetire(t, 1000, func(d *RefanOutDeps) { d.MaxRetireCall = time.Nanosecond })
	_, r := call(t, h, "retire=true&kind=job&dry_run=true", testAdminSecret)
	require.True(t, r.TimeBudgetHit)
	require.False(t, r.Done)
	require.Equal(t, "o1", r.NextAfterID, "exactly one listing of progress, then it hands back the cursor")
	require.Equal(t, 1, r.WouldRetire)
}
