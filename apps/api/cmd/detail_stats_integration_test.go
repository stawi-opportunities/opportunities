//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// catalogRow is one serving row in a state the worker or reconcile can
// leave it in.
type catalogRow struct {
	slug, issuer, status string
	hidden, expired      bool
}

func seedCatalog(t *testing.T, ctx context.Context, db *sql.DB, rows []catalogRow) {
	t.Helper()
	for _, r := range rows {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, issuing_entity, country, apply_url, status, hidden, deadline, posted_at)
			VALUES ('c-'||$1::text, $1::text, 'job', 'Role '||$1::text, NULLIF($2,''), 'KE', 'https://x.test/'||$1::text,
			        $3, $4, CASE WHEN $5 THEN now() - interval '1 day' ELSE NULL END, now())`,
			r.slug, r.issuer, r.status, r.hidden, r.expired)
		require.NoError(t, err)
	}
}

func detailBackend(t *testing.T, ctx context.Context) (*jobsPostgres, *sql.DB) {
	t.Helper()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	return newJobsPostgres(func(context.Context, bool) *gorm.DB { return g }), db
}

func TestJobDetail_404sListingsThatAreNotLive(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	seedCatalog(t, ctx, db, []catalogRow{
		{slug: "live", issuer: "Acme", status: "active"},
		{slug: "hidden", issuer: "Acme", status: "active", hidden: true},
		{slug: "expired", issuer: "Acme", status: "active", expired: true},
		{slug: "closed", issuer: "Acme", status: "inactive"},
	})
	h := jobByIDHandler(jm)
	get := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id, nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}

	rec := get("live")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "live", body["slug"])

	// The canonical id resolves too (dashboard cards hold only the id).
	require.Equal(t, http.StatusOK, get("c-live").Code)

	require.Equal(t, true, body["live"])

	// Saved-job surfaces can still resolve a closed listing explicitly.
	for _, id := range []string{"hidden", "expired", "closed"} {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id+"?include_closed=1", nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		h(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, id)
		var b map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &b))
		require.Equal(t, false, b["live"], id)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/opportunities/no-such-listing?include_closed=1", nil)
	req.SetPathValue("id", "no-such-listing")
	rec = httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)

	for _, id := range []string{"hidden", "expired", "closed", "no-such-listing"} {
		rec := get(id)
		require.Equal(t, http.StatusNotFound, rec.Code, "%s: %s", id, rec.Body.String())
		require.Equal(t, "application/json", rec.Header().Get("Content-Type"), id)
		var e map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e), id)
		require.Equal(t, "not found", e["error"], id)
	}
}

func TestStats_CountsEmployersOfLiveListings(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	seedCatalog(t, ctx, db, []catalogRow{
		{slug: "a1", issuer: "Acme", status: "active"},
		{slug: "a2", issuer: " acme ", status: "active"},
		{slug: "b1", issuer: "Beta Ltd", status: "active"},
		{slug: "c1", issuer: "Gamma", status: "active", hidden: true},
		{slug: "d1", issuer: "Delta", status: "active", expired: true},
		{slug: "e1", issuer: "Epsilon", status: "inactive"},
		{slug: "n1", issuer: "", status: "active"},
	})

	var got struct {
		TotalJobs      int `json:"total_jobs"`
		TotalCompanies int `json:"total_companies"`
		Countries      int `json:"countries"`
	}
	req := httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	rec := httptest.NewRecorder()
	jobStatsHandler(jm)(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, 4, got.TotalJobs)
	require.Equal(t, 2, got.TotalCompanies, "Acme (any case/spacing) and Beta Ltd")
	require.Equal(t, 1, got.Countries)
}
