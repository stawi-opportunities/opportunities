//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// explain returns the plan the planner picks for query.
func explain(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `EXPLAIN `+query, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		b.WriteString(line + "\n")
	}
	require.NoError(t, rows.Err())
	return b.String()
}

// seedBulkCatalog fills the catalog to production size (~6,000 live rows) with
// varied text, one listing in a hundred mentioning nurses, then vacuums and
// analyzes it as autovacuum does, so EXPLAIN shows the plan production gets.
// The VACUUM matters: rows inserted since the last one sit in the GIN index's
// pending list, which the planner prices as a full scan of that list, so a
// freshly bulk-loaded table plans a sequential scan instead.
func seedBulkCatalog(t *testing.T, ctx context.Context, db *sql.DB, n int) {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, description, issuing_entity, country, apply_url, posted_at, status, attributes)
		SELECT 'cat-'||i, 'cat-'||i, 'job',
		       (ARRAY['Accountant','Driver','Teacher','Electrician','Chef','Welder','Cashier','Analyst','Plumber','Designer'])[1 + i % 10]
		         || ' ' || (ARRAY['Lead','Assistant','Officer','Specialist','Manager'])[1 + (i / 10) % 5] || ' ' || i,
		       CASE WHEN i % 100 = 0 THEN 'Support the nurse team on the ward. ' ELSE '' END
		         || repeat('Duties include planning, reporting and stakeholder engagement for region ' || (i % 37) || '. ', 8),
		       'Employer ' || (i % 400),
		       (ARRAY['KE','UG','TZ','NG','ZA','GH'])[1 + i % 6],
		       'https://x.test/cat-'||i, now() - make_interval(days => i % 25), 'active', '{}'::jsonb
		FROM generate_series(1, $1) AS i`, n)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `VACUUM ANALYZE opportunities`)
	require.NoError(t, err)
}

const searchTSVIndex = "opportunities_search_tsv_gin"

func TestSearchPlan_TextQueriesUseTheSearchTSVIndex(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, searchFixture)
	seedBulkCatalog(t, ctx, db, 6000)

	cases := []struct {
		name string
		r    searchRequest
	}{
		{"query", searchRequest{Q: "registered nurse", Sort: "relevance", Limit: 20}},
		{"query with filters", searchRequest{Q: "nurse", Sort: "recent", Limit: 20,
			Filter: []map[string]any{{"equals": map[string]any{"country": "KE"}}, {"equals": map[string]any{"kind": "job"}}}}},
		{"any of the terms (related listings)", searchRequest{AnyTerms: []string{"registered", "nurse"}, Sort: "relevance", Limit: 24}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := jm.planSearch(ctx, db, tc.r)
			require.NoError(t, err)
			page := explain(t, ctx, db, plan.query, plan.args...)
			require.Contains(t, page, searchTSVIndex, "page query plan:\n%s", page)
			count := explain(t, ctx, db, plan.countSQL(), plan.countArgs...)
			require.Contains(t, count, searchTSVIndex, "count query plan:\n%s", count)
			t.Logf("page plan:\n%s", page)
		})
	}

	t.Run("the plain backend cannot use it", func(t *testing.T) {
		plain := newJobsPostgres(jm.pool).withSearchBackend("plain")
		plan, err := plain.planSearch(ctx, db, searchRequest{Q: "nurse", Limit: 20})
		require.NoError(t, err)
		require.NotContains(t, explain(t, ctx, db, plan.query, plan.args...), searchTSVIndex)
	})
}

// TestRelated_MatchesAnyTitleTerm is the regression for related listings
// that matched nothing: the plain backend searched for the literal text
// "registered or nurse". A listing sharing one title word must be found by
// the text match itself, not by the recent-listings fill, so the fixture
// buries it under more newer listings than the fill reads.
func TestRelated_MatchesAnyTitleTerm(t *testing.T) {
	for _, backend := range []string{"tsvector", "plain"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			jm, db := apiBackend(t, ctx)
			jm.withSearchBackend(backend)
			rows := []fixtureListing{
				{id: "src", title: "Registered Nurse", description: "Ward care.", country: "KE", postedDaysAgo: 1},
				{id: "midwife", title: "Nurse Midwife", description: "Maternity ward.", country: "KE", postedDaysAgo: 20},
				{id: "nurse-ug", title: "Nurse Educator", description: "Teaching.", country: "UG", postedDaysAgo: 2},
			}
			for i := range 30 {
				rows = append(rows, fixtureListing{
					id: fmt.Sprintf("filler-%02d", i), title: fmt.Sprintf("Warehouse Clerk %02d", i),
					description: "Stock.", country: "KE", postedDaysAgo: 2,
				})
			}
			seedListings(t, ctx, db, rows)

			req := httptest.NewRequest(http.MethodGet, "/api/opportunities/src/related?limit=4", nil)
			req.SetPathValue("id", "src")
			rec := httptest.NewRecorder()
			relatedHandler(jm)(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got struct {
				Results []searchResult `json:"results"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.NotEmpty(t, got.Results)
			require.Equal(t, "midwife", got.Results[0].Slug, "the shared title word ranks first")
			for _, r := range got.Results {
				require.NotEqual(t, "src", r.Slug)
				require.NotEqual(t, "nurse-ug", r.Slug, "same country only")
			}
		})
	}
}

func TestSearch_AggregateCacheMatchesFreshAndExpires(t *testing.T) {
	ctx := context.Background()
	fresh, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, searchFixture)
	aggs := newAggregateCache(300 * time.Millisecond)
	t.Cleanup(func() { _ = aggs.Close() })
	cached := newJobsPostgres(fresh.pool).withAggregateCache(aggs)

	r := searchRequest{Q: "nurse", Limit: 2, Count: true, Facets: true}
	want, err := fresh.SearchPage(ctx, r)
	require.NoError(t, err)
	got, err := cached.SearchPage(ctx, r)
	require.NoError(t, err)
	require.Equal(t, 3, want.Total)
	require.Equal(t, want.Total, got.Total)
	require.Equal(t, want.Facets, got.Facets)
	require.Equal(t, want.Next, got.Next)
	require.Len(t, got.Hits, 2)

	// A new match shows in the page at once; the count catches up within
	// the ttl.
	seedListings(t, ctx, db, []fixtureListing{{id: "rn-new", title: "Night Nurse", description: "Nights.", country: "KE"}})
	got, err = cached.SearchPage(ctx, searchRequest{Q: "nurse", Sort: "recent", Limit: 10, Count: true})
	require.NoError(t, err)
	require.Len(t, got.Hits, 4, "hits are never cached")
	require.Equal(t, 3, got.Total, "the count is reused within the ttl")
	require.Eventually(t, func() bool {
		got, err := cached.SearchPage(ctx, searchRequest{Q: "nurse", Limit: 10, Count: true})
		return err == nil && got.Total == 4
	}, 5*time.Second, 50*time.Millisecond)

	// Concurrent searches are safe and agree.
	errs := make(chan error, 16)
	for range 16 {
		go func() {
			p, err := cached.SearchPage(ctx, searchRequest{Q: "nurse", Limit: 5, Count: true, Facets: true})
			if err == nil && p.Total != 4 {
				err = fmt.Errorf("total %d, want 4", p.Total)
			}
			errs <- err
		}()
	}
	for range 16 {
		require.NoError(t, <-errs)
	}
}

func TestListRows_CarrySnippetNotDescription(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	long := "<p>" + strings.Repeat("Care for patients on the ward. ", 200) + "</p>"
	seedListings(t, ctx, db, []fixtureListing{{id: "long", title: "Ward Nurse", description: long, country: "KE"}})

	for _, target := range []string{"/api/search?q=nurse", "/api/feed?country=KE"} {
		t.Run(target, func(t *testing.T) {
			h := searchHandler(jm, nil, nil)
			if strings.HasPrefix(target, "/api/feed") {
				h = feedHandler(jm)
			}
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			h(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			require.NotContains(t, body, `"description"`)
			require.Contains(t, body, `"snippet":"Care for patients`)
			require.Less(t, len(body), len(long), "the list does not carry the body")
		})
	}

	t.Run("the job page keeps the full description", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/long", nil)
		req.SetPathValue("id", "long")
		rec := httptest.NewRecorder()
		jobByIDHandler(jm)(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		var got struct {
			Description string `json:"description"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Greater(t, len(got.Description), 5000)
	})
}

func TestReadiness_PingsTheDatabase(t *testing.T) {
	ctx := context.Background()
	jm, _ := apiBackend(t, ctx)
	c := newDBReadiness(func(ctx context.Context) (*sql.DB, error) { return jm.sqlDB(ctx, true) })
	require.NoError(t, c.CheckHealth())
}
