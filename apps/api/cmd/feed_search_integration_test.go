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

// fixtureListing is one row of the public catalog used by the API tests.
type fixtureListing struct {
	id, title, description, country, employmentType string
	categories                                      []string
	postedDaysAgo                                   int
	// employer defaults to one employer per listing.
	employer string
}

// seedListings inserts serving rows the way the worker leaves them. SQL is
// only the fixture here: the schema comes from the GORM models.
func seedListings(t *testing.T, ctx context.Context, db *sql.DB, rows []fixtureListing) {
	t.Helper()
	for _, r := range rows {
		attrs := map[string]any{}
		if len(r.categories) > 0 {
			attrs["categories"] = r.categories
		}
		raw, err := json.Marshal(attrs)
		require.NoError(t, err)
		employer := r.employer
		if employer == "" {
			employer = "Acme " + r.id
		}
		_, err = db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, description, issuing_entity, country, employment_type,
			 apply_url, posted_at, status, attributes)
			VALUES ($1::text, $1::text, 'job', $2, $3, $8, NULLIF($4,''), NULLIF($5,''),
			 'https://x.test/'||$1::text, now() - make_interval(days => $6), 'active', $7::jsonb)`,
			r.id, r.title, r.description, r.country, r.employmentType, r.postedDaysAgo, string(raw), employer)
		require.NoError(t, err)
	}
}

func apiBackend(t *testing.T, ctx context.Context) (*jobsPostgres, *sql.DB) {
	t.Helper()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	return newJobsPostgres(func(context.Context, bool) *gorm.DB { return g }), db
}

func getJSON(t *testing.T, h http.HandlerFunc, target string, out any) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	if out != nil && rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out), rec.Body.String())
	}
	return rec.Code
}

func tierSlugs(tr feedTierWire) []string {
	out := make([]string, 0, len(tr.Jobs))
	for _, j := range tr.Jobs {
		out = append(out, j.Slug)
	}
	return out
}

// feedTierWire / feedWire decode the feed responses as the SPA reads them.
type feedTierWire struct {
	ID         string         `json:"id"`
	Jobs       []searchResult `json:"jobs"`
	Cursor     string         `json:"cursor"`
	CursorNext string         `json:"cursor_next"`
	HasMore    bool           `json:"has_more"`
	Country    string         `json:"country"`
}

type feedWire struct {
	Tiers []feedTierWire `json:"tiers"`
}

var searchFixture = []fixtureListing{
	{id: "rn-ke", title: "Registered Nurse", description: "Ward care in Nairobi.", country: "KE", employmentType: "full_time", categories: []string{"Healthcare"}, postedDaysAgo: 5},
	{id: "np-ug", title: "Nurse Practitioner", description: "Clinic role.", country: "UG", employmentType: "part_time", postedDaysAgo: 3},
	{id: "cae-ke", title: "Clinical Account Executive", description: "Sell to hospitals; you will meet every nurse manager.", country: "KE", employmentType: "full_time", postedDaysAgo: 1},
	{id: "be-ke", title: "Backend Engineer", description: "Go and PostgreSQL.", country: "KE", employmentType: "full_time", categories: []string{"Programming"}, postedDaysAgo: 2},
	{id: "fe-ng", title: "Frontend Engineer", description: "React.", country: "NG", employmentType: "contract", categories: []string{"Programming"}, postedDaysAgo: 4},
}

func TestFeed_QueryFiltersAndRanksEveryTier(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, searchFixture)
	h := feedHandler(jm)

	t.Run("no query keeps the browse feed", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?country=KE", &got))
		require.Len(t, got.Tiers, 2)
		require.Equal(t, "local", got.Tiers[0].ID)
		require.ElementsMatch(t, []string{"rn-ke", "cae-ke", "be-ke"}, tierSlugs(got.Tiers[0]))
		require.Len(t, got.Tiers[1].Jobs, len(searchFixture))
	})

	t.Run("a query filters each tier and ranks title matches first", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?country=KE&q=nurse", &got))
		require.Len(t, got.Tiers, 2)
		require.Equal(t, []string{"rn-ke", "cae-ke"}, tierSlugs(got.Tiers[0]),
			"a title match outranks a newer description-only mention")
		global := tierSlugs(got.Tiers[1])
		require.ElementsMatch(t, []string{"rn-ke", "np-ug", "cae-ke"}, global)
		require.Equal(t, "cae-ke", global[len(global)-1], "description-only match ranks last")
	})

	t.Run("the default recent sort still ranks a query by relevance", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?country=KE&q=nurse&sort=recent", &got))
		require.Equal(t, []string{"rn-ke", "cae-ke"}, tierSlugs(got.Tiers[0]))
	})

	t.Run("a query nothing matches returns no tiers", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?country=KE&q=zzqxqzzqx", &got))
		require.Empty(t, got.Tiers)
	})

	t.Run("where text folds into the query", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?q=nurse&l=nairobi", &got))
		require.Len(t, got.Tiers, 1)
		require.Equal(t, []string{"rn-ke"}, tierSlugs(got.Tiers[0]))
	})

	t.Run("advertised filters apply to every tier", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?country=KE&category=programming", &got))
		require.Len(t, got.Tiers, 2)
		require.Equal(t, []string{"be-ke"}, tierSlugs(got.Tiers[0]))
		require.ElementsMatch(t, []string{"be-ke", "fe-ng"}, tierSlugs(got.Tiers[1]))

		got = feedWire{}
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?employment_type=contract", &got))
		require.Len(t, got.Tiers, 1)
		require.Equal(t, []string{"fe-ng"}, tierSlugs(got.Tiers[0]))
	})

	t.Run("the feed keeps live listings not re-seen for a month", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE opportunities SET last_seen_at = now() - interval '45 days' WHERE canonical_id = 'fe-ng'`)
		require.NoError(t, err)
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?country=NG", &got))
		require.Equal(t, "local", got.Tiers[0].ID)
		require.Equal(t, []string{"fe-ng"}, tierSlugs(got.Tiers[0]))
		_, err = db.ExecContext(ctx, `UPDATE opportunities SET last_seen_at = now() WHERE canonical_id = 'fe-ng'`)
		require.NoError(t, err)
	})

	t.Run("tier_limit caps each tier and yields a cursor", func(t *testing.T) {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed?tier_limit=2", &got))
		require.Len(t, got.Tiers, 1)
		require.Len(t, got.Tiers[0].Jobs, 2)
		require.True(t, got.Tiers[0].HasMore)
		require.NotEmpty(t, got.Tiers[0].Cursor)
	})
}

func TestFeedTier_PagesTheQueriedTier(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, searchFixture)
	h := feedTierHandler(jm)

	var page1 feedTierWire
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed/tier?tier=global&q=nurse&limit=2", &page1))
	require.ElementsMatch(t, []string{"rn-ke", "np-ug"}, tierSlugs(page1), "title matches first")
	require.True(t, page1.HasMore)
	require.NotEmpty(t, page1.CursorNext)

	var page2 feedTierWire
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed/tier?tier=global&q=nurse&limit=2&cursor="+page1.CursorNext, &page2))
	require.Equal(t, []string{"cae-ke"}, tierSlugs(page2))
	require.False(t, page2.HasMore)
	require.Empty(t, page2.CursorNext)

	var local feedTierWire
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed/tier?tier=local&country=ug&q=nurse", &local))
	require.Equal(t, []string{"np-ug"}, tierSlugs(local))

	// The SPA's loadTierPage sends the echoed scope, not a tier name.
	var spaLocal feedTierWire
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed/tier?q=nurse&category=&remote_type=&sort=recent&country=UG&countries=&language=&limit=25", &spaLocal))
	require.Equal(t, []string{"np-ug"}, tierSlugs(spaLocal))
	var spaGlobal feedTierWire
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed/tier?q=nurse&sort=recent&country=&countries=&language=&limit=25", &spaGlobal))
	require.Len(t, spaGlobal.Jobs, 3)

	var none feedTierWire
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/feed/tier?tier=global&q=zzqxqzzqx", &none))
	require.Empty(t, none.Jobs)
	require.False(t, none.HasMore)
}

func TestSearch_RanksTitleMatchesFirstAndEmptyIsEmpty(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, searchFixture)
	h := searchHandler(jm, nil, nil)

	var got struct {
		Results []searchResult `json:"results"`
		Total   int            `json:"total"`
	}
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search?q=nurse", &got))
	require.Equal(t, 3, got.Total)
	require.Equal(t, "cae-ke", got.Results[2].Slug, "description-only match ranks after title matches")

	got.Results, got.Total = nil, -1
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search?q=nurse&country=ug", &got))
	require.Equal(t, 1, got.Total)
	require.Equal(t, "np-ug", got.Results[0].Slug)

	got.Results, got.Total = nil, -1
	require.Equal(t, http.StatusOK, getJSON(t, h, "/api/search?q=zzqxqzzqx", &got))
	require.Zero(t, got.Total)
	require.Empty(t, got.Results)
}

func TestRelated_FindsSimilarListings(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, searchFixture)
	h := relatedHandler(jm)

	var got struct {
		Results []searchResult `json:"results"`
	}
	req := httptest.NewRequest(http.MethodGet, "/api/opportunities/rn-ke/related", nil)
	req.SetPathValue("id", "rn-ke")
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	slugs := make([]string, 0, len(got.Results))
	for _, r := range got.Results {
		slugs = append(slugs, r.Slug)
	}
	require.NotContains(t, slugs, "rn-ke", "never relates a listing to itself")
	require.NotEmpty(t, slugs, "a listing sharing no full title still finds neighbours")
	require.Contains(t, slugs, "cae-ke", "same country, shares the role word")
}
