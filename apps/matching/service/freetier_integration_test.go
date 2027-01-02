//go:build integration

package service_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	meV1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

const tierMatches = 12

// embeddingStore gives every candidate the same CV vector.
type embeddingStore struct{}

func (embeddingStore) LatestEmbedding(_ context.Context, id string) (eventsv1.CandidateEmbeddingV1, error) {
	return eventsv1.CandidateEmbeddingV1{CandidateID: id, Vector: []float32{1, 0, 0}}, nil
}

func (embeddingStore) LatestPreferences(_ context.Context, id string) (eventsv1.PreferencesUpdatedV1, error) {
	return eventsv1.PreferencesUpdatedV1{CandidateID: id}, nil
}

// knnHits returns the shared listings, best first, as the KNN would.
type knnHits struct{}

func (knnHits) KNNWithFilters(_ context.Context, _ httpv1.SearchRequest) ([]httpv1.SearchHit, error) {
	out := make([]httpv1.SearchHit, 0, tierMatches)
	for i := 1; i <= tierMatches; i++ {
		id := fmt.Sprintf("shared-o%02d", i)
		out = append(out, httpv1.SearchHit{
			CanonicalID: id, Slug: id, Title: "Title " + id, Company: "Co", ApplyURL: "https://x.test/" + id,
			Score: 1 - float64(i)*0.001,
		})
	}
	return out, nil
}

type tierEnv struct {
	t   *testing.T
	ctx context.Context
	db  *sql.DB
	mux *http.ServeMux
}

func newTierEnv(t *testing.T) *tierEnv {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	gate := &freetier.Gate{Limits: shortlistLimits(), Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)}
	auth := httpmw.NewCandidateAuth(nil) // X-Candidate-ID: the JWT sub in production

	mux := http.NewServeMux()
	me := &meV1.Deps{
		DB: db, Matches: matching.NewStore(db), MatchEvents: matching.NewEventLog(db),
		Rules: matching.NewRulesStore(db), IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db),
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour),
		FreeTier:         gate,
	}
	meV1.Mount(mux, me, auth)
	mux.Handle("POST /me/matches/{match_id}/dismiss", auth(meV1.DismissMatchHandler(me)))
	mux.Handle("GET /me/opportunities", auth(httpv1.OpportunitiesHandler(httpv1.OpportunitiesDeps{
		Store: matching.NewStore(db), FreeTier: gate,
	})))
	saved := auth(httpv1.SavedJobsHandler(httpv1.SavedJobsDeps{Store: savedjobs.NewStore(db), FreeTier: gate}))
	mux.Handle("POST /me/saved-jobs", saved)
	mux.Handle("DELETE /me/saved-jobs/{opportunity_id}", saved)
	mux.Handle("GET /candidates/match", auth(httpv1.MatchHandler(httpv1.MatchDeps{
		Store: embeddingStore{}, Search: knnHits{}, Persist: matching.NewStore(db), TopK: 50, FreeTier: gate,
	})))
	return &tierEnv{t: t, ctx: ctx, db: db, mux: mux}
}

// with returns e reporting to t (a subtest).
func (e *tierEnv) with(t *testing.T) *tierEnv {
	c := *e
	c.t = t
	return &c
}

func (e *tierEnv) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.db.ExecContext(e.ctx, q, args...)
	require.NoError(e.t, err)
}

// candidate seeds a candidate on subscription with tierMatches matches on
// their own listings <id>-o01 (best) … <id>-o12.
func (e *tierEnv) candidate(id, subscription string, withMatches bool) {
	e.t.Helper()
	e.exec(`INSERT INTO candidate_profiles (id, profile_id, subscription) VALUES ($1, $1, $2)`, id, subscription)
	if !withMatches {
		return
	}
	for i := 1; i <= tierMatches; i++ {
		opp := fmt.Sprintf("%s-o%02d", id, i)
		e.listing(opp)
		metadata := `{}`
		switch i {
		case 1:
			metadata = `{"fit":{"why":"Matches your 3 years as Nurse · Nairobi, Kenya · Senior",` +
				`"explanation":{"summary":"1 requirement matched from your CV/profile.",` +
				`"requirements_met":[{"requirement":"nursing","evidence":"Your profile lists nursing","source":"profile"}],` +
				`"why_now":{"reason":"profile_preferences","explanation":"Shown because this role matches your CV and job preferences."},` +
				`"model_version":"deterministic-1"}}}`
		case tierMatches:
			metadata = `{"fit":{"why":"Locked reason must never leak"}}`
		}
		e.exec(`INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score, metadata)
			VALUES ('m-'||$2::text, $1, $2, 'new', $3, $4::jsonb)`, id, opp, 0.99-float64(i)*0.01, metadata)
	}
}

func (e *tierEnv) listing(id string) {
	e.t.Helper()
	e.exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, issuing_entity, apply_url, status)
		VALUES ($1::text, $1::text, 'job', 'Title '||$1::text, 'Co', 'https://x.test/'||$1::text, 'active')
		ON CONFLICT (canonical_id) DO NOTHING`, id)
}

func (e *tierEnv) do(method, path, cand string, body any) (int, string) {
	e.t.Helper()
	var rdr *bytes.Reader
	if body == nil {
		rdr = bytes.NewReader(nil)
	} else {
		b, err := json.Marshal(body)
		require.NoError(e.t, err)
		rdr = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, rdr)
	r.Header.Set("X-Candidate-ID", cand)
	r.Header.Set("Idempotency-Key", fmt.Sprintf("k-%d", time.Now().UnixNano()))
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (e *tierEnv) get(path, cand string) map[string]any {
	e.t.Helper()
	code, body := e.do(http.MethodGet, path, cand, nil)
	require.Equal(e.t, http.StatusOK, code, "%s: %s", path, body)
	var out map[string]any
	require.NoError(e.t, json.Unmarshal([]byte(body), &out), body)
	return out
}

// pages follows next_cursor and returns every page body.
func (e *tierEnv) pages(path, cand string) []map[string]any {
	e.t.Helper()
	var out []map[string]any
	next := ""
	for i := 0; i < 50; i++ {
		p := path
		if next != "" {
			p += "&cursor=" + url.QueryEscape(next)
		}
		page := e.get(p, cand)
		out = append(out, page)
		next, _ = page["next_cursor"].(string)
		if next == "" {
			return out
		}
		// The cursor is readable base64 JSON: keep it decoded in the page so
		// the leak checks see it, and an unpaid cursor carries no score.
		raw, err := base64.URLEncoding.DecodeString(next)
		require.NoError(e.t, err)
		page["decoded_cursor"] = string(raw)
		if strings.HasPrefix(cand, "free") {
			var c map[string]any
			require.NoError(e.t, json.Unmarshal(raw, &c))
			require.EqualValues(e.t, 0, c["s"], "%s: an unpaid cursor carries a score", path)
		}
	}
	e.t.Fatalf("%s: endless pagination", path)
	return nil
}

func items(page map[string]any) []map[string]any {
	raw, _ := page["items"].([]any)
	if raw == nil {
		raw, _ = page["matches"].([]any)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}

func oppIDs(rows []map[string]any) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		id, _ := r["opportunity_id"].(string)
		if id == "" {
			id, _ = r["canonical_id"].(string)
		}
		out = append(out, id)
	}
	return out
}

func listingIDs(prefix string, from, to int) []string {
	out := []string{}
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("%s-o%02d", prefix, i))
	}
	return out
}

// requireNothingOf fails when body mentions any of the ids (their titles
// and match ids contain them too).
func requireNothingOf(t *testing.T, what, body string, ids []string) {
	t.Helper()
	for _, id := range ids {
		require.NotContains(t, body, id, "%s leaks the locked match %s", what, id)
	}
}

// shortlistLimits are the shipped free limits (visibleMatches 1, within the
// roadmap P0-11 1 to 3 range). These tests prove the shipped gate on every
// route: the visible shortlist with fit reasons, then only an opaque locked
// count, never a locked match or its reason.
func shortlistLimits() freetier.Limits {
	return freetier.Default()
}

// An unpaid candidate gets the free shortlist from every API route that
// serves matches: the first matches in full, then only an opaque locked
// count; no fit score or apply URL; locked matches cannot be fetched,
// viewed or dismissed by id, dismissing never reveals one, and saved jobs
// are capped. A paid candidate gets everything.
func TestFreeTier_EnforcedOnEveryRoute(t *testing.T) {
	e := newTierEnv(t)
	limits := shortlistLimits()
	visible, preview := limits.VisibleMatches, limits.LockedPreview
	require.Positive(t, visible)
	require.Less(t, visible+preview, tierMatches, "the seed has matches beyond the locked preview")

	e.candidate("free-1", "free", true)
	e.candidate("paid-1", "paid", true)
	unlocked := listingIDs("free-1", 1, visible)
	locked := listingIDs("free-1", visible+1, tierMatches)

	t.Run("feed: matches", func(t *testing.T) {
		e := e.with(t)
		for _, path := range []string{
			"/me/opportunities?filter=matches",
			"/me/opportunities?filter=matches&limit=100&min_score=0.7",
			"/me/opportunities?filter=matches&limit=1",
		} {
			var raw strings.Builder
			var rows []map[string]any
			for _, page := range e.pages(path, "free-1") {
				b, _ := json.Marshal(page)
				raw.Write(b)
				rows = append(rows, items(page)...)
				require.EqualValues(t, preview, page["locked_count"], path)
			}
			requireNothingOf(t, path, raw.String(), locked)
			require.NotContains(t, raw.String(), "Locked reason must never leak", path)
			require.Equal(t, unlocked, oppIDs(rows), path)
			require.NotEmpty(t, rows[0]["reason"], "each visible match shows its fit reason")
			require.Equal(t, "Matches your 3 years as Nurse · Nairobi, Kenya · Senior", rows[0]["reason"])
			require.Contains(t, rows[0], "fit_explanation")
			for _, r := range rows {
				require.NotContains(t, r, "score", path)
				require.NotContains(t, r, "apply_url", path)
				require.NotEmpty(t, r["reason"], "every visible match has a reason")
			}
		}
	})

	t.Run("feed: all, paged", func(t *testing.T) {
		e := e.with(t)
		var raw strings.Builder
		var rows []map[string]any
		for _, page := range e.pages("/me/opportunities?filter=all&limit=1", "free-1") {
			b, _ := json.Marshal(page)
			raw.Write(b)
			rows = append(rows, items(page)...)
		}
		requireNothingOf(t, "filter=all", raw.String(), locked)
		require.NotContains(t, raw.String(), "Locked reason must never leak")
		require.ElementsMatch(t, unlocked, oppIDs(rows))
	})

	t.Run("extension api: list", func(t *testing.T) {
		e := e.with(t)
		for _, path := range []string{
			"/api/me/matches?limit=100",
			"/api/me/matches?limit=2",
			"/api/me/matches?limit=100&status=new,viewed,applying,applied,dismissed,overflow",
		} {
			var raw strings.Builder
			var rows []map[string]any
			for _, page := range e.pages(path, "free-1") {
				b, _ := json.Marshal(page)
				raw.Write(b)
				rows = append(rows, items(page)...)
				require.EqualValues(t, preview, page["locked_count"], path)
			}
			requireNothingOf(t, path, raw.String(), locked)
			require.NotContains(t, raw.String(), "Locked reason must never leak", path)
			require.ElementsMatch(t, unlocked, oppIDs(rows), path)
			for _, r := range rows {
				require.NotContains(t, r, "score", path)
				require.NotContains(t, r, "rerank_score", path)
				require.NotContains(t, r, "apply_url", path)
				require.NotEmpty(t, r["reason"], "every visible match has a reason")
			}
		}
	})

	t.Run("extension api: a locked match by id is not found", func(t *testing.T) {
		e := e.with(t)
		id := "m-" + locked[0]
		for _, c := range []struct{ method, path string }{
			{http.MethodGet, "/api/me/matches/" + id},
			{http.MethodPost, "/api/me/matches/" + id + "/view"},
			{http.MethodPost, "/api/me/matches/" + id + "/dismiss"},
			{http.MethodPost, "/me/matches/" + id + "/dismiss"},
		} {
			code, body := e.do(c.method, c.path, "free-1", nil)
			require.Equal(t, http.StatusNotFound, code, "%s %s: %s", c.method, c.path, body)
			requireNothingOf(t, c.path, body, locked)
			require.NotContains(t, body, "Locked reason must never leak")
		}
		var status string
		require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT status FROM candidate_matches WHERE match_id = $1`, id).Scan(&status))
		require.Equal(t, "new", status, "a locked match cannot be dismissed")

		m := e.get("/api/me/matches/m-"+unlocked[0], "free-1")
		require.Equal(t, unlocked[0], m["opportunity_id"])
		require.NotContains(t, m, "score")
		require.NotContains(t, m, "apply_url")
		require.Equal(t, "Matches your 3 years as Nurse · Nairobi, Kenya · Senior", m["reason"])
		require.Contains(t, m, "fit_explanation")
	})

	t.Run("dismissing an unlocked match reveals no locked one", func(t *testing.T) {
		e := e.with(t)
		code, body := e.do(http.MethodPost, "/me/matches/m-"+unlocked[0]+"/dismiss", "free-1", nil)
		require.Equal(t, http.StatusOK, code, body)
		requireNothingOf(t, "dismiss", body, locked)
		page := e.get("/me/opportunities?filter=matches&limit=100", "free-1")
		require.Equal(t, unlocked[1:], oppIDs(items(page)))
		requireNothingOf(t, "after dismiss", fmt.Sprint(page), locked)
		require.NotContains(t, fmt.Sprint(page), "Locked reason must never leak")
		require.EqualValues(t, preview, page["locked_count"])
	})

	t.Run("a saved job stays saved, not unlocked", func(t *testing.T) {
		e := e.with(t)
		code, body := e.do(http.MethodPost, "/me/saved-jobs", "free-1", map[string]string{"opportunity_id": locked[0]})
		require.Equal(t, http.StatusNoContent, code, body)
		page := e.get("/me/opportunities?filter=starred", "free-1")
		rows := items(page)
		require.Equal(t, []string{locked[0]}, oppIDs(rows))
		require.NotContains(t, rows[0], "match_id", "the saved row loses its link to the locked match")
		require.NotContains(t, rows[0], "reason", "the saved row loses the locked match's reason")
		require.NotContains(t, rows[0], "fit_explanation")
		require.NotContains(t, rows[0], "score")
		require.NotContains(t, rows[0], "apply_url")
		requireNothingOf(t, "matches after saving a locked one", fmt.Sprint(e.get("/me/opportunities?filter=matches&limit=100", "free-1")), locked)
		code, _ = e.do(http.MethodDelete, "/me/saved-jobs/"+locked[0], "free-1", nil)
		require.Equal(t, http.StatusNoContent, code)
	})

	t.Run("saved jobs are capped", func(t *testing.T) {
		e := e.with(t)
		for i := 1; i <= limits.SavedJobsLimit; i++ {
			id := fmt.Sprintf("save-%02d", i)
			e.listing(id)
			code, body := e.do(http.MethodPost, "/me/saved-jobs", "free-1", map[string]string{"opportunity_id": id})
			require.Equal(t, http.StatusNoContent, code, body)
		}
		e.listing("save-over")
		code, body := e.do(http.MethodPost, "/me/saved-jobs", "free-1", map[string]string{"opportunity_id": "save-over"})
		require.Equal(t, http.StatusPaymentRequired, code, body)
		require.Contains(t, body, "saved_jobs_limit")
		code, _ = e.do(http.MethodPost, "/me/saved-jobs", "free-1", map[string]string{"opportunity_id": "save-01"})
		require.Equal(t, http.StatusNoContent, code, "re-saving a saved job is fine")

		for i := 1; i <= limits.SavedJobsLimit+2; i++ {
			id := fmt.Sprintf("save-%02d", i)
			e.listing(id)
			code, body := e.do(http.MethodPost, "/me/saved-jobs", "paid-1", map[string]string{"opportunity_id": id})
			require.Equal(t, http.StatusNoContent, code, "paid: %s", body)
		}
	})

	t.Run("match run", func(t *testing.T) {
		e := e.with(t)
		e.candidate("free-2", "free", false)
		e.candidate("paid-2", "paid", false)
		for i := 1; i <= tierMatches; i++ {
			e.listing(fmt.Sprintf("shared-o%02d", i))
		}
		// Free seekers are not matched on request (owner decision
		// 2026-12-09): no rows, nothing stored, subscription_required.
		code, body := e.do(http.MethodGet, "/candidates/match", "free-2", nil)
		require.Equal(t, http.StatusOK, code, body)
		requireNothingOf(t, "/candidates/match", body, listingIDs("shared", 1, tierMatches))
		var free map[string]any
		require.NoError(t, json.Unmarshal([]byte(body), &free))
		require.Empty(t, items(free))
		require.Equal(t, true, free["subscription_required"])
		require.EqualValues(t, 0, free["locked_count"], "nothing was matched for them")

		paid := e.get("/candidates/match", "paid-2")
		rows := items(paid)
		require.Len(t, rows, tierMatches)
		require.NotContains(t, paid, "locked_count")
		for _, r := range rows {
			require.Contains(t, r, "score")
			require.Contains(t, r, "apply_url")
		}
	})

	t.Run("ats report: the free shortlist only, unless the config allows all", func(t *testing.T) {
		e := e.with(t)
		gate := &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: e.db}, Shortlist: matching.NewStore(e.db)}
		deps := httpv1.ATSReportDeps{DB: e.db, Matches: matching.NewStore(e.db), FreeTier: gate}

		jobs, limited, lockedN, err := httpv1.ATSReportJobs(e.ctx, deps, "free-1", 15)
		require.NoError(t, err)
		require.True(t, limited)
		ids := make([]string, 0, len(jobs))
		for _, j := range jobs {
			ids = append(ids, j.OpportunityID)
			require.Zero(t, j.Score)
			require.Empty(t, j.ApplyURL)
		}
		require.ElementsMatch(t, unlocked[1:], ids, "the shortlist minus the dismissed one")
		require.Equal(t, preview, lockedN)
		requireNothingOf(t, "ats report", fmt.Sprintf("%+v", jobs), locked)

		jobs, limited, lockedN, err = httpv1.ATSReportJobs(e.ctx, deps, "paid-1", 15)
		require.NoError(t, err)
		require.False(t, limited)
		require.Len(t, jobs, tierMatches)
		require.Zero(t, lockedN)
		require.NotZero(t, jobs[0].Score)
		require.NotEmpty(t, jobs[0].ApplyURL)

		gate.Limits.ATSReportFullMatches = true
		jobs, limited, _, err = httpv1.ATSReportJobs(e.ctx, deps, "free-1", 15)
		require.NoError(t, err)
		require.False(t, limited)
		require.Greater(t, len(jobs), visible, "the owner's switch gives free users the full report")
	})

	t.Run("paid gets everything", func(t *testing.T) {
		e := e.with(t)
		all := listingIDs("paid-1", 1, tierMatches)
		page := e.get("/me/opportunities?filter=matches&limit=100", "paid-1")
		require.Equal(t, all, oppIDs(items(page)))
		require.NotContains(t, page, "locked_count")
		for _, r := range items(page) {
			require.Contains(t, r, "score")
			require.Contains(t, r, "apply_url")
			require.NotEmpty(t, r["reason"], "every paid match also has a reason")
		}
		page = e.get("/api/me/matches?limit=100", "paid-1")
		require.ElementsMatch(t, all, oppIDs(items(page)))
		require.NotContains(t, page, "locked_count")
		for _, r := range items(page) {
			require.NotEmpty(t, r["reason"], "every paid match also has a reason")
		}
		m := e.get("/api/me/matches/m-paid-1-o12", "paid-1")
		require.Contains(t, m, "score")
		require.Contains(t, m, "apply_url")
		require.NotEmpty(t, m["reason"])
	})
}

// /candidates/match runs no match for an unpaid candidate (owner decision
// 2026-12-09: free seekers search jobs themselves). Matches background
// matching stored for them are never shown by it, only counted, and the
// count leaves out matches an older CV produced. The row's product id
// differs from the profile id (the JWT sub, under which matches are
// stored).
func TestFreeTier_MatchRunDoesNotMatchAFreeSeeker(t *testing.T) {
	e := newTierEnv(t)
	const sub = "prof-newcv"
	e.exec(`INSERT INTO candidate_profiles (id, profile_id, subscription) VALUES ('xid-newcv-000000001', $1, 'free')`, sub)
	for i := 1; i <= tierMatches; i++ {
		e.listing(fmt.Sprintf("shared-o%02d", i))
	}
	for i := 1; i <= 3; i++ {
		opp := fmt.Sprintf("oldcv-o%02d", i)
		e.listing(opp)
		e.exec(`INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score, last_matched_at)
			VALUES ('m-'||$2::text, $1, $2, 'new', 1.0, now() - interval '2 days')`, sub, opp)
	}
	// The new CV replaced the embedding yesterday.
	e.exec(`INSERT INTO candidate_match_indexes (candidate_id, embedding, embedded_at)
		VALUES ($1, array_fill(0.1::real, ARRAY[1024])::vector, now() - interval '1 day')`, sub)

	code, body := e.do(http.MethodGet, "/candidates/match", sub, nil)
	require.Equal(t, http.StatusOK, code, body)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	require.Empty(t, items(got))
	require.Equal(t, true, got["subscription_required"])
	require.NotContains(t, body, "oldcv-")
	require.NotContains(t, body, "shared-")
	var n int
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM candidate_matches WHERE candidate_id = $1 AND opportunity_id LIKE 'shared-%'`, sub).Scan(&n))
	require.Zero(t, n, "no match run stored anything")
}
