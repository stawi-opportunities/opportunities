//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Rows written before ingest derived categories get one from the catalog
// fixture; /api/categories then lists them with counts, the category page
// filters by the slug, and list rows carry their category and a clean title.
func TestCategories_ListedWithCountsAfterTheFixture(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	jm := newJobsPostgres(func(context.Context, bool) *gorm.DB { return g })

	for i, title := range []string{"Backend Engineer", "Frontend Developer", "Sales Executive", "Registered Nurse", "DATA ANALYST &amp; REPORTING"} {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at)
			VALUES ($1::text, $1::text, 'job', $2, 'https://x.test/'||$1::text, now())`, "r"+string(rune('0'+i)), title)
		require.NoError(t, err)
	}

	list := func() []facetEntry {
		t.Helper()
		rec := httptest.NewRecorder()
		categoriesHandler(jm, nil)(rec, httptest.NewRequest(http.MethodGet, "/api/categories", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Categories []facetEntry `json:"categories"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body.Categories
	}
	require.Empty(t, list(), "legacy rows carry no categories")

	_, err = catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, []facetEntry{
		{Key: "programming", Count: 2},
		{Key: "data", Count: 1},
		{Key: "healthcare", Count: 1},
		{Key: "sales", Count: 1},
	}, list())

	req := httptest.NewRequest(http.MethodGet, "/api/categories/data/opportunities", nil)
	req.SetPathValue("slug", "data")
	rec := httptest.NewRecorder()
	categoryJobsHandler(jm)(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var page struct {
		Results []searchResult `json:"results"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	require.Len(t, page.Results, 1)
	require.Equal(t, "Data Analyst & Reporting", page.Results[0].Title)
	require.Equal(t, "data", page.Results[0].Category)
}

// Rows the fixture has not reached yet still display a clean title.
func TestSearchResult_CleansTitlesOnRead(t *testing.T) {
	r := toSearchResult(job{Slug: "s", Title: "IT OFFICER &amp;amp; ADMIN", IssuingEntity: "A &amp; B"}, nil)
	require.Equal(t, "IT Officer & Admin", r.Title)
	require.Equal(t, "A & B", r.Company)
}
