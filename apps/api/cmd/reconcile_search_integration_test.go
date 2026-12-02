//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// F26: once a completed full crawl's reconciliation has run, a listing the
// crawl no longer observed (removed from the board) is gone from the public
// search, while a listing it observed stays; an expired listing (deadline
// passed) is excluded too. Runs against the full production schema
// (GORM models + capability SQL) and the real ingest/command write paths.
func TestSearch_ExcludesListingsDeactivatedByReconcile(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(context.Context, bool) *gorm.DB { return g }
	store := jobqueue.New(dbFn).WithReconcilePolicy(jobqueue.ReconcilePolicy{
		Mode: jobqueue.ReconcileEnforce, MaxFraction: 1, MaxRows: 100, MissedPasses: 1,
	})

	ingest := func(external, hardKey, canonical, title string, deadline *time.Time) {
		t.Helper()
		body, mErr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: "v-" + external, SourceID: "s1", ExternalID: external, HardKey: hardKey,
			Kind: "job", Title: title, ApplyURL: "https://x.test/" + external, ScrapedAt: time.Now().UTC(),
		}))
		require.NoError(t, mErr)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{
			VariantID: "v-" + external, SourceID: "s1", IdempotencyKey: "k-" + external, Payload: body,
		}))
		items, cErr := store.Claim(ctx, "w", 1, time.Minute)
		require.NoError(t, cErr)
		require.Len(t, items, 1)
		_, cErr = store.Complete(ctx, items[0], jobqueue.Canonical{
			CandidateID: canonical, HardKey: hardKey, Kind: "job", SourceID: "s1", ExternalID: external,
			Title: title, ApplyURL: "https://x.test/" + external, SeenAt: time.Now().UTC(),
			Deadline: deadline, Attributes: map[string]any{},
		})
		require.NoError(t, cErr)
	}
	past := time.Now().UTC().Add(-time.Hour)

	// First full crawl.
	ingest("gone-1", "hk-gone", "c-gone", "Removed Role", nil)
	ingest("live-1", "hk-live", "c-live", "Live Role", nil)
	ingest("exp-1", "hk-exp", "c-exp", "Expired Role", &past)
	// Second full crawl observes only the live listing.
	runStartedAt := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	ingest("live-2", "hk-live", "c-live", "Live Role", nil)

	search := func() map[string]bool {
		t.Helper()
		rows, _, _, sErr := newJobsPostgres(dbFn).withSearchBackend("plain").Search(ctx, "", nil, "", 50, 0, nil)
		require.NoError(t, sErr)
		got := map[string]bool{}
		for _, r := range rows {
			got[r.CanonicalID] = true
		}
		return got
	}
	before := search()
	require.True(t, before["c-gone"], "visible until the reconciliation runs")
	require.False(t, before["c-exp"], "an expired listing is never served")

	require.NoError(t, store.RequestSourceReconcile(ctx, jobqueue.ReconcileRequest{
		SourceID: "s1", CrawlStartedAt: runStartedAt, JobsFound: 1, JobsEmitted: 1,
	}))
	cmd, err := store.ClaimCatalogCommand(ctx, "w", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, cmd)
	out, err := store.RunCatalogCommand(ctx, *cmd)
	require.NoError(t, err)
	require.Equal(t, jobqueue.CommandApplied, out)

	after := search()
	require.True(t, after["c-live"], "a listing the crawl observed stays searchable")
	require.False(t, after["c-gone"], "a removed listing is excluded from search")
	require.False(t, after["c-exp"])
	n, err := newJobsPostgres(dbFn).Count(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, n, "counts exclude it too")
}

// H7: a listing its source stopped showing, on a board no crawl ever vouched
// for as complete (so no reconcile covers it), is taken down by the worker's
// retention expiry sweep: gone from search and counts, and its job page
// answers 404 like an unknown slug. A listing the source still shows stays.
func TestPublicAPI_ExcludesListingsTakenDownByExpiry(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(context.Context, bool) *gorm.DB { return g }
	store := jobqueue.New(dbFn)
	require.NoError(t, g.Create(&domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"}, Type: domain.SourceGenericHTML,
		BaseURL: "https://s1.example.com", Status: domain.SourceActive,
	}).Error)

	now := time.Now().UTC()
	ingest := func(key string, seenAt time.Time) {
		t.Helper()
		body, mErr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: "v-" + key, SourceID: "s1", ExternalID: key, HardKey: "hk-" + key,
			Kind: "job", Title: "Role " + key, ApplyURL: "https://x.test/" + key, ScrapedAt: seenAt,
		}))
		require.NoError(t, mErr)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{
			VariantID: "v-" + key, SourceID: "s1", IdempotencyKey: "k-" + key, Payload: body,
		}))
		items, cErr := store.Claim(ctx, "w", 1, time.Minute)
		require.NoError(t, cErr)
		require.Len(t, items, 1)
		_, cErr = store.Complete(ctx, items[0], jobqueue.Canonical{
			CandidateID: "c-" + key, HardKey: "hk-" + key, Kind: "job", SourceID: "s1", ExternalID: key,
			Title: "Role " + key, ApplyURL: "https://x.test/" + key, SeenAt: seenAt, Attributes: map[string]any{},
		})
		require.NoError(t, cErr)
	}
	ingest("closed", now.Add(-12*24*time.Hour))
	for _, k := range []string{"live1", "live2", "live3", "live4"} {
		ingest(k, now.Add(-time.Hour))
	}
	for i, started := range []time.Time{now.Add(-6 * 24 * time.Hour), now.Add(-3 * time.Hour)} {
		require.NoError(t, g.Exec(`INSERT INTO crawl_runs (id, source_id, status, started_at, completed_at, jobs_found)
			VALUES (?, 's1', 'completed', ?, ?, 4)`, fmt.Sprintf("run-%d", i), started, started.Add(time.Minute)).Error)
	}
	var closedSlug string
	require.NoError(t, g.Raw(`SELECT slug FROM opportunities WHERE canonical_id='c-closed'`).Scan(&closedSlug).Error)
	require.NotEmpty(t, closedSlug)

	jm := newJobsPostgres(dbFn).withSearchBackend("plain")
	detail := func(id string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id, nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		jobByIDHandler(jm)(rec, req)
		return rec.Code
	}
	searchBody := func() string {
		rec := httptest.NewRecorder()
		searchHandler(jm, nil, nil)(rec, httptest.NewRequest(http.MethodGet, "/api/search", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}
	require.Equal(t, http.StatusOK, detail(closedSlug), "public until the sweep runs")
	require.Contains(t, searchBody(), closedSlug)

	res, err := store.ExpireStale(ctx, jobqueue.DefaultExpiryPolicy(), now)
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.EqualValues(t, 1, res[0].Expired)

	require.Equal(t, http.StatusNotFound, detail(closedSlug))
	require.Equal(t, http.StatusNotFound, detail("c-closed"))
	require.NotContains(t, searchBody(), closedSlug)
	require.Equal(t, http.StatusOK, detail("c-live1"))
	n, err := jm.Count(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 4, n)
}
