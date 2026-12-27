//go:build integration

package main

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// variedFixture is the shape of a real morning: two countries' listings are
// the newest, one employer posts in several countries, and the other
// countries' last listings are a few days older.
func variedFixture() []fixtureListing {
	var rows []fixtureListing
	for i := range 6 {
		n := strconv.Itoa(i)
		rows = append(rows,
			fixtureListing{id: "ng-" + n, country: "NG", employer: "Terminal Ltd", postedDaysAgo: 0},
			fixtureListing{id: "ke-" + n, country: "KE", employer: "Clinic " + n, postedDaysAgo: 0})
	}
	return append(rows,
		fixtureListing{id: "br-mine", country: "BR", employer: "Mining Group", postedDaysAgo: 1},
		fixtureListing{id: "au-mine", country: "AU", employer: "Mining Group PLC", postedDaysAgo: 2},
		fixtureListing{id: "us-1", country: "US", postedDaysAgo: 3},
		fixtureListing{id: "de-1", country: "DE", postedDaysAgo: 4},
		fixtureListing{id: "in-1", country: "IN", postedDaysAgo: 5},
		fixtureListing{id: "fr-old", country: "FR", postedDaysAgo: 12},
		fixtureListing{id: "gb-old", country: "GB", postedDaysAgo: 10},
	)
}

func TestFeed_WorldwideTierMixesCountriesAndEmployers(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	rows := variedFixture()
	country := map[string]string{}
	for i := range rows {
		rows[i].title = "Cook " + rows[i].id
		country[rows[i].id] = rows[i].country
	}
	seedListings(t, ctx, db, rows)

	global := func(t *testing.T, target string) []string {
		t.Helper()
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, feedHandler(jm), target, &got), target)
		last := got.Tiers[len(got.Tiers)-1]
		require.Equal(t, "global", last.ID)
		return tierSlugs(last)
	}

	t.Run("the first page is one listing per country and employer, newest first", func(t *testing.T) {
		for _, visitor := range []string{"US", "IN", "DE", "BR", "KE", ""} {
			got := global(t, "/api/feed?tier_limit=6&country="+visitor)
			require.Len(t, got, 6)
			require.ElementsMatch(t, []string{"KE", "NG"}, []string{country[got[0]], country[got[1]]}, "today's listings lead")
			require.Equal(t, []string{"br-mine", "us-1", "de-1", "in-1"}, got[2:],
				"Australia's only listing is by an employer the round already shows")
		}
	})

	t.Run("pages cover every listing once and end with the older ones, newest first", func(t *testing.T) {
		var all []string
		cursor := ""
		for range len(rows) {
			var page feedTierWire
			require.Equal(t, http.StatusOK, getJSON(t, feedTierHandler(jm), "/api/feed/tier?tier=global&limit=5&cursor="+cursor, &page))
			all = append(all, tierSlugs(page)...)
			if cursor = page.CursorNext; cursor == "" {
				break
			}
		}
		want := make([]string, 0, len(rows))
		for _, r := range rows {
			want = append(want, r.id)
		}
		require.ElementsMatch(t, want, all)
		require.Equal(t, []string{"gb-old", "fr-old"}, all[len(all)-2:])
	})

	t.Run("a cursor of the plain order this feed had before still pages", func(t *testing.T) {
		keys := browseKeys("recent")
		old := encodeCursor(orderSignature(keys, "", ""), "", keys, []any{time.Now().Add(-9 * 24 * time.Hour), time.Now(), "x"})
		var page feedTierWire
		require.Equal(t, http.StatusOK, getJSON(t, feedTierHandler(jm), "/api/feed/tier?tier=global&cursor="+old, &page))
		require.Equal(t, []string{"gb-old", "fr-old"}, tierSlugs(page))
	})

	t.Run("a filter applies inside the rounds", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE opportunities SET employment_type = 'contract' WHERE canonical_id IN ('au-mine','ng-3','ng-4')`)
		require.NoError(t, err)
		got := global(t, "/api/feed?tier_limit=6&employment_type=contract")
		require.Len(t, got, 3)
		require.Equal(t, "au-mine", got[1], "the employer's other listing does not match, so this one is its first")
	})

	t.Run("another sort keeps its exact order", func(t *testing.T) {
		for _, id := range global(t, "/api/feed?tier_limit=4&sort=posted_at") {
			require.Contains(t, []string{"KE", "NG"}, country[id])
		}
	})
}

// Every country reads one shared first page, so the ranking runs once.
func TestFeed_WorldwideTierIsSharedByCountries(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	c := newAggregateCache(time.Minute)
	defer func() { _ = c.Close() }()
	jm.withAggregateCache(c)
	seedListings(t, ctx, db, []fixtureListing{
		{id: "de-1", title: "Cook", country: "DE", categories: []string{"Hospitality"}},
		{id: "br-1", title: "Cook", country: "BR", postedDaysAgo: 1},
	})
	global := func(target string) feedTierWire {
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, feedHandler(jm), target, &got))
		return got.Tiers[len(got.Tiers)-1]
	}
	first := global("/api/feed?country=US&tier_limit=1")
	seedListings(t, ctx, db, []fixtureListing{{id: "in-1", title: "Cook", country: "IN"}})

	shared := global("/api/feed?country=FR&tier_limit=1")
	require.Equal(t, first, shared)
	require.Equal(t, []string{"de-1"}, tierSlugs(shared))
	require.Equal(t, "Hospitality", shared.Jobs[0].Category)

	require.Contains(t, tierSlugs(global("/api/feed?country=FR&tier_limit=9")), "in-1", "another size is another page")
	require.Contains(t, tierSlugs(global("/api/feed?tier_limit=1&employment_type=&kind=job")), "in-1", "a filtered feed is read fresh")

	var next feedTierWire
	require.Equal(t, http.StatusOK, getJSON(t, feedTierHandler(jm), "/api/feed/tier?tier=global&limit=5&cursor="+shared.CursorNext, &next))
	require.Contains(t, tierSlugs(next), "br-1")
	require.NotContains(t, tierSlugs(next), "de-1")
}

// TestSearchPlan_VariedFirstPageCost measures the worldwide tier against the
// plain newest-first page on a 50,000-listing catalog. The numbers are logged
// for the PR; the assertion guards against an order of magnitude regression.
func TestSearchPlan_VariedFirstPageCost(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedVolumeCatalog(t, ctx, db, 50000)

	v := newVariedOrder(time.Now())
	measure := func(r searchRequest) float64 {
		plan, err := jm.planSearch(ctx, db, r)
		require.NoError(t, err)
		ms, _ := explainAnalyzeMedian(t, ctx, db, 5, plan.query, plan.args...)
		return ms
	}
	all := []map[string]any{allTimeFilter()}
	plain := measure(searchRequest{Filter: all, Sort: "recent", Limit: 20})
	varied := measure(searchRequest{Filter: all, Sort: "recent", Limit: 20, Varied: &v})
	t.Logf("plain %.1f ms, varied %.1f ms", plain, varied)
	require.Less(t, varied, plain*5+20)
}
