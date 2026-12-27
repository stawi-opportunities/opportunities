//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// A listing from the designated smoke-test source is never public: the
// schema refuses it unhidden, ingest stores it hidden, and search, latest,
// the feed and the detail page leave it out while a real listing ingested
// the same way is served.
func TestSmokeTestSourceListingsAreNeverPublic(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(context.Context, bool) *gorm.DB { return g }
	store := jobqueue.New(dbFn)

	ingest := func(source, external, hardKey, canonical, title string) {
		t.Helper()
		body, mErr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: "v-" + external, SourceID: source, ExternalID: external, HardKey: hardKey,
			Kind: "job", Title: title, ApplyURL: "https://x.test/" + external, ScrapedAt: time.Now().UTC(),
		}))
		require.NoError(t, mErr)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{
			VariantID: "v-" + external, SourceID: source, IdempotencyKey: "k-" + external, Payload: body,
		}))
		items, cErr := store.Claim(ctx, "w", 1, time.Minute)
		require.NoError(t, cErr)
		require.Len(t, items, 1)
		_, cErr = store.Complete(ctx, items[0], jobqueue.Canonical{
			CandidateID: canonical, HardKey: hardKey, Kind: "job", SourceID: source, ExternalID: external,
			Title: title, ApplyURL: "https://x.test/" + external, SeenAt: time.Now().UTC(), Attributes: map[string]any{},
		})
		require.NoError(t, cErr)
	}

	// The schema refuses a visible smoke-test listing, whoever writes it.
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, source_id, title, issuing_entity, apply_url, status, hidden)
		VALUES ('c-raw', 'zz-smoke-raw', 'job', $1, 'Smoke Role', 'Example Smoke Test Ltd', 'https://x.test/raw', 'active', false)`,
		jobqueue.SmokeTestSourceID)
	require.ErrorContains(t, err, "opportunities_smoke_source_hidden")

	ingest("s-real", "real-1", "hk-real", "c-real", "Backend Engineer")
	ingest(jobqueue.SmokeTestSourceID, "smoke-1", "hk-smoke", "c-smoke", "Backend Engineer Smoke")
	// A second observation (the ingest update path) keeps it hidden.
	ingest(jobqueue.SmokeTestSourceID, "smoke-2", "hk-smoke", "c-smoke-2", "Backend Engineer Smoke")

	var hidden bool
	require.NoError(t, g.Raw(`SELECT hidden FROM opportunities WHERE canonical_id = 'c-smoke'`).Scan(&hidden).Error)
	require.True(t, hidden, "ingest stores a smoke-test listing hidden")
	require.NoError(t, g.Raw(`SELECT hidden FROM opportunities WHERE canonical_id = 'c-real'`).Scan(&hidden).Error)
	require.False(t, hidden)

	var smokeSlug, realSlug string
	require.NoError(t, g.Raw(`SELECT slug FROM opportunities WHERE canonical_id = 'c-smoke'`).Scan(&smokeSlug).Error)
	require.NoError(t, g.Raw(`SELECT slug FROM opportunities WHERE canonical_id = 'c-real'`).Scan(&realSlug).Error)
	jm := newJobsPostgres(dbFn).withSearchBackend("plain")

	serve := func(h http.HandlerFunc, path, id string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if id != "" {
			req.SetPathValue("id", id)
		}
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}
	for _, c := range []struct {
		name string
		h    http.HandlerFunc
		path string
	}{
		{"search", searchHandler(jm, nil, nil), "/api/search?q=backend"},
		{"search all", searchHandler(jm, nil, nil), "/api/search"},
		{"latest", latestHandler(jm), "/api/opportunities/latest"},
		{"feed", feedHandler(jm), "/api/feed?country=KE"},
	} {
		rec := serve(c.h, c.path, "")
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", c.name, rec.Body.String())
		require.NotContains(t, rec.Body.String(), smokeSlug, c.name)
		require.NotContains(t, rec.Body.String(), "Smoke", c.name)
	}
	require.Contains(t, serve(searchHandler(jm, nil, nil), "/api/search?q=backend", "").Body.String(), realSlug,
		"a real listing ingested the same way is served")

	// An operator cannot unhide it either: a clear 409, and it stays hidden.
	admin := &jobsAdmin{db: dbFn, crawlDB: dbFn}
	req := httptest.NewRequest(http.MethodPost, "/admin/opportunities/"+smokeSlug+"/unhide", nil)
	req.SetPathValue("slug", smokeSlug)
	rec := httptest.NewRecorder()
	admin.handleUnhide(rec, req)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "smoke_source_hidden")

	for _, id := range []string{"c-smoke", smokeSlug} {
		rec := serve(jobByIDHandler(jm), "/api/opportunities/"+id, id)
		require.Equal(t, http.StatusNotFound, rec.Code, "%s: %s", id, rec.Body.String())
	}
}
