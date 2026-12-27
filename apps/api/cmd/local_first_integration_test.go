//go:build integration

package main

import (
	"context"
	"database/sql"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// localFirstFixture: fresh (inside the 7-day window) listings in Kenya,
// Nigeria, Uganda, the US, Germany and Venezuela, plus two listings older
// than the window. Every listing is a cook in the hospitality category, so
// a query and a category filter match them all.
var localFirstFixture = []fixtureListing{
	{id: "us-1", country: "US", postedDaysAgo: 0},
	{id: "de-1", country: "DE", postedDaysAgo: 1},
	{id: "ng-1", country: "NG", postedDaysAgo: 2},
	{id: "ke-1", country: "KE", postedDaysAgo: 3},
	{id: "ug-1", country: "UG", postedDaysAgo: 4},
	{id: "ke-2", country: "KE", postedDaysAgo: 5},
	{id: "ve-1", country: "VE", postedDaysAgo: 6},
	{id: "us-old", country: "US", postedDaysAgo: 15},
	{id: "ke-old", country: "KE", postedDaysAgo: 20},
}

// recencyOrder is the fixture newest first: the order before local-first,
// and the order every filtered request must keep.
var recencyOrder = []string{"us-1", "de-1", "ng-1", "ke-1", "ug-1", "ke-2", "ve-1", "us-old", "ke-old"}

func seedLocalFirst(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	rows := slices.Clone(localFirstFixture)
	for i := range rows {
		rows[i].title = "Cook " + rows[i].id
		rows[i].description = "Prepare meals for the household."
		rows[i].categories = []string{"Hospitality"}
	}
	seedListings(t, ctx, db, rows)
}

type searchWire struct {
	Results    []searchResult `json:"results"`
	CursorNext string         `json:"cursor_next"`
	HasMore    bool           `json:"has_more"`
}

func listingPage(t *testing.T, jm *jobsPostgres, target string) ([]string, searchWire) {
	t.Helper()
	var got searchWire
	require.Equal(t, 200, getJSON(t, searchHandler(jm, nil, nil), target, &got), target)
	out := make([]string, 0, len(got.Results))
	for _, r := range got.Results {
		out = append(out, r.Slug)
	}
	return out, got
}

func TestSearch_DefaultListingIsLocalFirst(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedLocalFirst(t, ctx, db)

	for near, want := range map[string][]string{
		"KE": {"ke-1", "ke-2", "us-1", "de-1", "ng-1", "ug-1", "ve-1", "us-old", "ke-old"},
		"ng": {"ng-1", "us-1", "de-1", "ke-1", "ug-1", "ke-2", "ve-1", "us-old", "ke-old"},
		"DE": {"de-1", "us-1", "ng-1", "ke-1", "ug-1", "ke-2", "ve-1", "us-old", "ke-old"},
		"VE": {"ve-1", "us-1", "de-1", "ng-1", "ke-1", "ug-1", "ke-2", "us-old", "ke-old"},
	} {
		t.Run("a visitor from "+near+" sees that country, then everywhere newest first", func(t *testing.T) {
			got, _ := listingPage(t, jm, "/api/search?kind=job&sort=recent&near="+near)
			require.Equal(t, want, got)
		})
	}

	for name, target := range map[string]string{
		"unknown visitor":            "/api/search?kind=job&sort=recent",
		"no kind":                    "/api/search",
		"a country with no listings": "/api/search?kind=job&near=BR",
		"Cloudflare unknown (XX)":    "/api/search?kind=job&near=XX",
		"Tor (T1)":                   "/api/search?kind=job&near=T1",
		"malformed visitor country":  "/api/search?kind=job&near=%27%3B--",
	} {
		t.Run(name+" sees the newest first, no country preferred", func(t *testing.T) {
			got, _ := listingPage(t, jm, target)
			require.Equal(t, recencyOrder, got)
		})
	}

	t.Run("an unknown visitor pages the plain order", func(t *testing.T) {
		var all []string
		target := "/api/search?kind=job&limit=4"
		for range 4 {
			page, wire := listingPage(t, jm, target)
			all = append(all, page...)
			if !wire.HasMore {
				break
			}
			target = "/api/search?kind=job&limit=4&cursor=" + url.QueryEscape(wire.CursorNext)
		}
		require.Equal(t, recencyOrder, all)
	})

	t.Run("listings older than the window keep plain recency, wherever they are", func(t *testing.T) {
		got, _ := listingPage(t, jm, "/api/search?kind=job&near=KE")
		require.Equal(t, []string{"us-old", "ke-old"}, got[len(got)-2:],
			"a 20-day-old Kenyan listing does not outrank a 15-day-old US one")
	})

	t.Run("filtered, searched and re-sorted listings keep their exact order", func(t *testing.T) {
		for _, q := range []string{
			"category=hospitality",
			"employment_type=&category=hospitality",
			"q=cook",
			"l=household",
			"sort=closing_soon",
			"sort=quality",
			"remote_type=&salary_min=0",
		} {
			plain, _ := listingPage(t, jm, "/api/search?kind=job&"+q)
			for _, near := range []string{"KE", "NG", "US"} {
				got, _ := listingPage(t, jm, "/api/search?kind=job&"+q+"&near="+near)
				require.Equal(t, plain, got, "%s near=%s", q, near)
			}
		}
		got, _ := listingPage(t, jm, "/api/search?kind=job&category=hospitality&near=KE")
		require.Equal(t, recencyOrder, got)
		got, _ = listingPage(t, jm, "/api/search?kind=job&country=KE&near=NG")
		require.Equal(t, []string{"ke-1", "ke-2", "ke-old"}, got, "a country filter is exact, newest first")
	})

	t.Run("pages resume the order their cursor was cut from", func(t *testing.T) {
		var all []string
		target := "/api/search?kind=job&limit=3&near=KE"
		for range 5 {
			page, wire := listingPage(t, jm, target)
			all = append(all, page...)
			if !wire.HasMore {
				break
			}
			// The browser asks for the next page without near: the cursor
			// carries the visitor's order.
			target = "/api/search?kind=job&limit=3&cursor=" + url.QueryEscape(wire.CursorNext)
		}
		require.Equal(t, []string{"ke-1", "ke-2", "us-1", "de-1", "ng-1", "ug-1", "ve-1", "us-old", "ke-old"}, all)
	})

	t.Run("offset paging keeps plain recency on every page", func(t *testing.T) {
		// An offset cannot carry the order it was cut from, and the window
		// moves at UTC midnight, so offset pages would skip or repeat rows.
		for _, target := range []string{
			"/api/search?kind=job&near=KE&offset=0&limit=50",
			"/api/search?kind=job&near=KE&cursor=0&limit=50",
		} {
			got, _ := listingPage(t, jm, target)
			require.Equal(t, recencyOrder, got, target)
		}
		var all []string
		for off := 0; off < len(recencyOrder); off += 3 {
			got, _ := listingPage(t, jm, "/api/search?kind=job&near=KE&limit=3&offset="+strconv.Itoa(off))
			all = append(all, got...)
		}
		require.Equal(t, recencyOrder, all)
		got, _ := listingPage(t, jm, "/api/search?kind=job&near=KE&limit=3&cursor=3")
		require.Equal(t, recencyOrder[3:6], got)
	})

	t.Run("a local-first cursor does not resume a filtered listing", func(t *testing.T) {
		_, wire := listingPage(t, jm, "/api/search?kind=job&limit=3&near=KE")
		require.NotEmpty(t, wire.CursorNext)
		code := getJSON(t, searchHandler(jm, nil, nil),
			"/api/search?kind=job&limit=3&category=hospitality&cursor="+url.QueryEscape(wire.CursorNext), nil)
		require.Equal(t, 400, code)
	})
}

// seedVolumeCatalog fills the catalog with n live listings across African and
// other countries, posted over the last 40 days, then vacuums and analyzes it
// as autovacuum does, so EXPLAIN ANALYZE shows the plan production gets.
func seedVolumeCatalog(t *testing.T, ctx context.Context, db *sql.DB, n int) {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, description, issuing_entity, country, apply_url, posted_at, last_seen_at, status, attributes)
		SELECT 'vol-'||i, 'vol-'||i, CASE WHEN i % 10 = 0 THEN 'scholarship' ELSE 'job' END,
		       (ARRAY['Accountant','Driver','Teacher','Cook','House Help','Watchman','Farm Worker','Nurse','Plumber','Designer'])[1 + i % 10] || ' ' || i,
		       repeat('Duties include planning, reporting and stakeholder engagement. ', 6),
		       'Employer ' || (i % 900),
		       (ARRAY['KE','NG','UG','TZ','ZA','GH','US','DE','VE','GB','IN','FR'])[1 + i % 12],
		       'https://x.test/vol-'||i, now() - make_interval(hours => (i * 7) % (40 * 24)),
		       now() - make_interval(hours => i % 600), 'active', '{}'::jsonb
		FROM generate_series(1, $1) AS i`, n)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `VACUUM ANALYZE opportunities`)
	require.NoError(t, err)
}

var executionTime = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)

// explainAnalyzeMedian runs EXPLAIN ANALYZE runs times (after a warm-up) and
// returns the median execution time in ms and the last plan.
func explainAnalyzeMedian(t *testing.T, ctx context.Context, db *sql.DB, runs int, query string, args ...any) (float64, string) {
	t.Helper()
	var times []float64
	var plan string
	for i := range runs + 1 {
		plan = explainText(t, ctx, db, `EXPLAIN (ANALYZE, BUFFERS) `+query, args...)
		m := executionTime.FindStringSubmatch(plan)
		require.Len(t, m, 2, plan)
		ms, err := strconv.ParseFloat(m[1], 64)
		require.NoError(t, err)
		if i > 0 {
			times = append(times, ms)
		}
	}
	sort.Float64s(times)
	return times[len(times)/2], plan
}

func explainText(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		out += line + "\n"
	}
	require.NoError(t, rows.Err())
	return out
}

// TestSearchPlan_LocalFirstFirstPageCost measures the first page of the
// default listing (the /jobs/ request) before and after local-first on a
// 50,000-listing catalog. The numbers are logged for the PR; the assertion
// only guards against an order of magnitude regression.
func TestSearchPlan_LocalFirstFirstPageCost(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedVolumeCatalog(t, ctx, db, 50000)

	kind := []map[string]any{{"equals": map[string]any{"kind": "job"}}}
	lf := newLocalFirst("KE", time.Now())
	generic := newLocalFirst("", time.Now())
	cases := []struct {
		name string
		r    searchRequest
	}{
		{"before: recency", searchRequest{Filter: kind, Sort: "recent", Limit: 20}},
		{"after: visitor KE", searchRequest{Filter: kind, Sort: "recent", Limit: 20, LocalFirst: &lf}},
		{"after: unknown visitor", searchRequest{Filter: kind, Sort: "recent", Limit: 20, LocalFirst: &generic}},
	}
	got := map[string]float64{}
	for _, tc := range cases {
		plan, err := jm.planSearch(ctx, db, tc.r)
		require.NoError(t, err)
		ms, text := explainAnalyzeMedian(t, ctx, db, 7, plan.query, plan.args...)
		got[tc.name] = ms
		t.Logf("%s: median execution %.2f ms\n%s", tc.name, ms, text)
	}
	before := got["before: recency"]
	for _, name := range []string{"after: visitor KE", "after: unknown visitor"} {
		require.Less(t, got[name], before*5+20, "%s costs %.2f ms against %.2f ms before", name, got[name], before)
	}
}
