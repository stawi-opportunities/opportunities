//go:build integration

package main

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// informalFixture holds everyday jobs titled in English or Swahili, as
// East African ads write them, and an office decoy.
var informalFixture = []fixtureListing{
	{id: "cook-nbi", title: "Cook", description: "Cook needed for a busy restaurant in Nairobi.", country: "KE", postedDaysAgo: 2},
	{id: "mpishi-ad", title: "Mpishi anahitajika", description: "Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678", country: "KE", postedDaysAgo: 1},
	{id: "guard-ksm", title: "Security Guard", description: "Night shift security guard, Kisumu.", country: "KE", postedDaysAgo: 3},
	{id: "watchman-ksm", title: "Watchman", description: "Watchman needed, night shift, Kisumu", country: "KE", postedDaysAgo: 1},
	{id: "driver-msa", title: "Driver", description: "Company driver with a clean licence, Mombasa.", country: "KE", postedDaysAgo: 2},
	{id: "nanny-kile", title: "Nanny", description: "Live-in nanny for two children in Kileleshwa.", country: "KE", postedDaysAgo: 2},
	{id: "farm-hand", title: "Farm hand", description: "Farm hand for a dairy farm in Nyeri.", country: "KE", postedDaysAgo: 2},
	{id: "accountant", title: "Accountant", description: "Prepare monthly accounts in Nairobi.", country: "KE", postedDaysAgo: 1},
	// Decoys holding the words of an occupation's other name apart.
	{id: "inhouse", title: "In-house Counsel", description: "Help the board with in-house legal matters.", country: "KE", postedDaysAgo: 1},
	{id: "inhouse-helpdesk", title: "In-house Help Desk Analyst", description: "First-line IT support for staff.", country: "KE", postedDaysAgo: 1},
	{id: "house-help", title: "House help", description: "House help needed in Westlands, live in.", country: "KE", postedDaysAgo: 2},
	{id: "nanny-inhouse", title: "Nanny", description: "Nanny needed, in-house accommodation provided.", country: "KE", postedDaysAgo: 2},
	{id: "infosec", title: "Security Engineer", description: "Guard our systems; security reviews.", country: "KE", postedDaysAgo: 1},
}

// People search for everyday work by the name they use, English or
// Swahili: each finds the listings named the other way too, and nothing
// unrelated.
func TestSearch_OccupationNamesInEnglishAndSwahili(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, informalFixture)
	h := searchHandler(jm, nil, nil)

	cases := []struct {
		q    string
		want []string
	}{
		{"mpishi", []string{"cook-nbi", "mpishi-ad"}},
		{"cook", []string{"cook-nbi", "mpishi-ad"}},
		{"chef", []string{"cook-nbi", "mpishi-ad"}},
		{"mpishi nairobi", []string{"cook-nbi", "mpishi-ad"}},
		{"watchman", []string{"guard-ksm", "watchman-ksm"}},
		{"askari", []string{"guard-ksm", "watchman-ksm"}},
		{"mlinzi", []string{"guard-ksm", "watchman-ksm"}},
		{"dereva", []string{"driver-msa"}},
		{"housegirl", []string{"house-help", "nanny-inhouse", "nanny-kile"}},
		{"yaya", []string{"house-help", "nanny-inhouse", "nanny-kile"}},
		{"nanny", []string{"house-help", "nanny-inhouse", "nanny-kile"}},
		{"shamba", []string{"farm-hand"}},
	}
	for _, tc := range cases {
		t.Run(tc.q, func(t *testing.T) {
			slugs, total := searchSlugs(t, h, tc.q)
			slices.Sort(slugs)
			require.Equal(t, tc.want, slugs, "q=%q", tc.q)
			require.Equal(t, len(tc.want), total, "the count matches the page")
		})
	}

	// The query's own wording still ranks first.
	slugs, _ := searchSlugs(t, h, "Mpishi anahitajika")
	require.Equal(t, "mpishi-ad", slugs[0])
}
