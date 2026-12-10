//go:build integration

package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type facetWire struct {
	Total  int                     `json:"total"`
	Facets map[string][]facetEntry `json:"facets"`
}

func facetCount(entries []facetEntry, key string) (int, bool) {
	for _, e := range entries {
		if e.Key == key {
			return e.Count, true
		}
	}
	return 0, false
}

// TestSearchFacets_FollowTheActiveFilters is the regression for facets that
// led to "No jobs match": a Kenyan healthcare list offered the global
// Part-time count. Every count a filtered list offers must be the total
// that choosing the option lists.
func TestSearchFacets_FollowTheActiveFilters(t *testing.T) {
	ctx := context.Background()
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached=%v", cached), func(t *testing.T) {
			jm, db := apiBackend(t, ctx)
			if cached {
				c := newAggregateCache(time.Minute)
				t.Cleanup(func() { _ = c.Close() })
				jm.withAggregateCache(c)
			}
			hc := []string{"healthcare"}
			seedListings(t, ctx, db, []fixtureListing{
				{id: "ke-nurse-1", title: "Nurse", description: "Ward.", country: "KE", employmentType: "full time", categories: hc, postedDaysAgo: 1},
				{id: "ke-nurse-2", title: "Clinical Officer", description: "Clinic.", country: "KE", employmentType: "full_time", categories: hc, postedDaysAgo: 2},
				{id: "ke-nurse-3", title: "Pharmacist", description: "Pharmacy.", country: "KE", employmentType: "contractor", categories: hc, postedDaysAgo: 2},
				{id: "ke-nurse-4", title: "Lab Tech", description: "Lab.", country: "KE", employmentType: "job", categories: hc, postedDaysAgo: 3},
				{id: "ug-nurse", title: "Midwife", description: "Maternity.", country: "UG", employmentType: "contract", categories: hc, postedDaysAgo: 1},
				{id: "ke-dev-1", title: "Developer", description: "Code.", country: "KE", employmentType: "part time", categories: []string{"programming"}, postedDaysAgo: 1},
				{id: "us-pt-1", title: "Cashier", description: "Till.", country: "US", employmentType: "part-time", categories: []string{"retail"}, postedDaysAgo: 1},
				{id: "us-pt-2", title: "Barista", description: "Coffee.", country: "US", employmentType: "part_time", categories: []string{"hospitality"}, postedDaysAgo: 1},
			})
			h := searchHandler(jm, nil, nil)

			var got facetWire
			require.Equal(t, 200, getJSON(t, h, "/api/search?country=KE&category=healthcare", &got))
			require.Equal(t, 4, got.Total)

			_, hasPartTime := facetCount(got.Facets["employment_type"], "part_time")
			require.False(t, hasPartTime, "no Kenyan healthcare listing is part-time: %v", got.Facets["employment_type"])
			n, _ := facetCount(got.Facets["employment_type"], "full_time")
			require.Equal(t, 2, n, "full time and full_time are one option")
			n, _ = facetCount(got.Facets["employment_type"], "contract")
			require.Equal(t, 1, n, "contractor folds into contract")
			_, hasJob := facetCount(got.Facets["employment_type"], "job")
			require.False(t, hasJob, `"job" says nothing about the employment`)

			// The country family ignores the country filter: Uganda stays
			// on offer with its healthcare count, the US (no healthcare) not.
			n, _ = facetCount(got.Facets["country"], "UG")
			require.Equal(t, 1, n)
			_, hasUS := facetCount(got.Facets["country"], "US")
			require.False(t, hasUS)
			n, _ = facetCount(got.Facets["category"], "programming")
			require.Equal(t, 1, n, "the category family ignores the category filter")

			// Every offered option lists exactly its count.
			for _, e := range got.Facets["employment_type"] {
				var sel facetWire
				require.Equal(t, 200, getJSON(t, h, "/api/search?country=KE&category=healthcare&employment_type="+e.Key, &sel))
				require.Equal(t, e.Count, sel.Total, "employment_type=%s", e.Key)
			}

			// A canonical filter matches every spelling.
			var pt facetWire
			require.Equal(t, 200, getJSON(t, h, "/api/search?employment_type=part_time", &pt))
			require.Equal(t, 3, pt.Total)

			// An unfiltered browse keeps the kind-wide facets.
			var all facetWire
			require.Equal(t, 200, getJSON(t, h, "/api/search", &all))
			n, _ = facetCount(all.Facets["employment_type"], "part_time")
			require.Equal(t, 3, n)
		})
	}
}

// TestSearchFacets_TextQueryCountsItsMatches: a searched list's facets
// count the listings the text matches.
func TestSearchFacets_TextQueryCountsItsMatches(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, []fixtureListing{
		{id: "n1", title: "Registered Nurse", description: "Ward.", country: "KE", postedDaysAgo: 1},
		{id: "n2", title: "Nurse Aide", description: "Ward.", country: "UG", postedDaysAgo: 1},
		{id: "d1", title: "Truck Driver", description: "Routes.", country: "NG", postedDaysAgo: 1},
	})
	var got facetWire
	require.Equal(t, 200, getJSON(t, searchHandler(jm, nil, nil), "/api/search?q=nurse", &got))
	require.Equal(t, 2, got.Total)
	_, hasNG := facetCount(got.Facets["country"], "NG")
	require.False(t, hasNG)
	n, _ := facetCount(got.Facets["country"], "KE")
	require.Equal(t, 1, n)
}
