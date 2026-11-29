//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type kindRow struct {
	id, kind, title, category string
	attrs                     map[string]any
}

// Every kind is one more category of opportunity: the same endpoints serve
// it, filter it by kind and category, and count it.
var kindFixture = []kindRow{
	{id: "j-acct", kind: "job", title: "Senior Accountant", category: "finance"},
	{id: "j-teach", kind: "job", title: "Mathematics Teacher", category: "education"},
	{id: "s-cs", kind: "scholarship", title: "DAAD Masters Scholarship", category: "stem", attrs: map[string]any{"field_of_study": "Computer Science", "degree_level": "masters"}},
	{id: "s-mph", kind: "scholarship", title: "Public Health Scholarship", category: "medicine", attrs: map[string]any{"field_of_study": "Public Health", "degree_level": "masters"}},
	{id: "t-ict", kind: "tender", title: "Supply of ICT Equipment", category: "it", attrs: map[string]any{"procurement_domain": "ICT"}},
	{id: "t-books", kind: "tender", title: "Supply of Textbooks", category: "education", attrs: map[string]any{"procurement_domain": "Education"}},
	{id: "d-saas", kind: "deal", title: "50% off SaaS", category: "subscriptions"},
	{id: "f-clim", kind: "funding", title: "Climate Adaptation Grant", category: "climate", attrs: map[string]any{"focus_area": "Climate"}},
}

func kindsAPI(t *testing.T, ctx context.Context) (*jobsPostgres, *opportunity.Registry, *sql.DB) {
	t.Helper()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	for _, r := range kindFixture {
		attrs := map[string]any{"categories": []string{r.category}}
		for k, v := range r.attrs {
			attrs[k] = v
		}
		raw, mErr := json.Marshal(attrs)
		require.NoError(t, mErr)
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, issuing_entity, country, apply_url, posted_at, attributes)
			VALUES ($1::text, $1::text, $2, $3, 'Issuer', 'KE', 'https://x.test/'||$1::text, now(), $4::jsonb)`, r.id, r.kind, r.title, string(raw))
		require.NoError(t, err)
	}
	_, file, _, _ := runtime.Caller(0)
	reg, err := opportunity.LoadFromDir(filepath.Join(filepath.Dir(file), "..", "..", "..", "definitions", "opportunity-kinds"))
	require.NoError(t, err)
	return newJobsPostgres(func(context.Context, bool) *gorm.DB { return g }), reg, db
}

type categoryWire struct {
	Key   string         `json:"key"`
	Label string         `json:"label"`
	Count int            `json:"count"`
	Kinds map[string]int `json:"kinds"`
}

func slugsOf(rs []searchResult) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Slug)
	}
	return out
}

func TestKinds_ServedConsistently(t *testing.T) {
	ctx := context.Background()
	jm, reg, _ := kindsAPI(t, ctx)

	t.Run("categories count every kind", func(t *testing.T) {
		var got struct {
			Categories []categoryWire `json:"categories"`
		}
		require.Equal(t, http.StatusOK, getJSON(t, categoriesHandler(jm, reg), "/api/categories", &got))
		byKey := map[string]categoryWire{}
		for _, c := range got.Categories {
			byKey[c.Key] = c
		}
		require.Len(t, byKey, 7)
		require.Equal(t, categoryWire{Key: "education", Label: "Education", Count: 2, Kinds: map[string]int{"job": 1, "tender": 1}}, byKey["education"])
		require.Equal(t, categoryWire{Key: "stem", Label: "STEM", Count: 1, Kinds: map[string]int{"scholarship": 1}}, byKey["stem"])
		require.Equal(t, "Education", got.Categories[0].Label, "most listings first")
	})

	t.Run("categories of one kind", func(t *testing.T) {
		var got struct {
			Kind       string         `json:"kind"`
			Categories []categoryWire `json:"categories"`
		}
		require.Equal(t, http.StatusOK, getJSON(t, categoriesHandler(jm, reg), "/api/categories?kind=scholarship", &got))
		require.Equal(t, "scholarship", got.Kind)
		require.ElementsMatch(t, []categoryWire{
			{Key: "stem", Label: "STEM", Count: 1, Kinds: map[string]int{"scholarship": 1}},
			{Key: "medicine", Label: "Medicine", Count: 1, Kinds: map[string]int{"scholarship": 1}},
		}, got.Categories)
	})

	t.Run("category listings filter by kind", func(t *testing.T) {
		get := func(target string) []string {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.SetPathValue("slug", "education")
			rec := httptest.NewRecorder()
			categoryJobsHandler(jm)(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			var page struct {
				Results []searchResult `json:"results"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
			return slugsOf(page.Results)
		}
		require.ElementsMatch(t, []string{"j-teach", "t-books"}, get("/api/categories/education/opportunities"))
		require.Equal(t, []string{"t-books"}, get("/api/categories/education/opportunities?kind=tender"))
	})

	t.Run("search filters by kind, category and kind attributes, with facets of that kind", func(t *testing.T) {
		var got struct {
			Results []searchResult          `json:"results"`
			Total   int                     `json:"total"`
			Facets  map[string][]facetEntry `json:"facets"`
		}
		h := searchHandler(jm, reg, nil)
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search?kind=scholarship", &got))
		require.ElementsMatch(t, []string{"s-cs", "s-mph"}, slugsOf(got.Results))
		for _, r := range got.Results {
			require.Equal(t, "scholarship", r.Kind)
			require.NotEmpty(t, r.Category)
		}
		require.ElementsMatch(t, []facetEntry{{Key: "stem", Count: 1}, {Key: "medicine", Count: 1}}, got.Facets["category"])
		require.Equal(t, []facetEntry{{Key: "scholarship", Count: 2}}, got.Facets["kind"])
		require.Equal(t, []facetEntry{{Key: "masters", Count: 2}}, got.Facets["degree_level"])
		require.ElementsMatch(t, []facetEntry{{Key: "Computer Science", Count: 1}, {Key: "Public Health", Count: 1}}, got.Facets["field_of_study"])

		got.Results = nil
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search?kind=scholarship&field_of_study=Public%20Health", &got))
		require.Equal(t, []string{"s-mph"}, slugsOf(got.Results))

		got.Results = nil
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search?category=education", &got))
		require.ElementsMatch(t, []string{"j-teach", "t-books"}, slugsOf(got.Results))

		got.Results = nil
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search?kind=tender&procurement_domain=ICT", &got))
		require.Equal(t, []string{"t-ict"}, slugsOf(got.Results))

		// No kind: every kind is searched, and the kind facet counts them.
		got.Results, got.Facets = nil, nil
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search", &got))
		require.Equal(t, len(kindFixture), got.Total)
		require.ElementsMatch(t, []facetEntry{{Key: "job", Count: 2}, {Key: "scholarship", Count: 2}, {Key: "tender", Count: 2},
			{Key: "deal", Count: 1}, {Key: "funding", Count: 1}}, got.Facets["kind"])
	})

	t.Run("feed filters by kind", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, feedHandler(jm), "/api/feed?country=KE&kind=funding", &got))
		require.Len(t, got.Tiers, 2)
		require.Equal(t, []string{"f-clim"}, tierSlugs(got.Tiers[0]))
		require.Equal(t, []string{"f-clim"}, tierSlugs(got.Tiers[1]))
	})

	t.Run("detail serves every kind", func(t *testing.T) {
		for _, r := range kindFixture {
			req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+r.id, nil)
			req.SetPathValue("id", r.id)
			rec := httptest.NewRecorder()
			jobByIDHandler(jm)(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, r.id)
			var body map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, r.kind, body["kind"], r.id)
			require.Equal(t, r.category, body["category"], r.id)
		}
	})
}
