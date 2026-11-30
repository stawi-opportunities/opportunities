//go:build integration

package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// pastedTitleFixture holds a listing whose title people paste whole, decoys
// that share most of its words, and titles whose meaning sits in symbols or
// accents.
var pastedTitleFixture = []fixtureListing{
	{id: "sa-kansai", title: "Solutions Architect (Pre-sales) - Kansai Region", description: "Customer workshops.", postedDaysAgo: 9},
	{id: "sa-tokyo", title: "Solutions Architect (Pre-sales) - Tokyo Region", description: "Customer workshops in the Kansai and Kanto regions.", postedDaysAgo: 1},
	{id: "sa-presales", title: "Pre-sales Solutions Architect", description: "Kansai region accounts.", postedDaysAgo: 1},
	{id: "sa-osaka", title: "Solutions Architect (Post-sales) - Osaka, Kansai Region", description: "Support.", postedDaysAgo: 1},
	{id: "sa-senior", title: "Senior Solutions Architect", description: "Pre-sales for the Kansai region.", postedDaysAgo: 1},
	{id: "cpp", title: "C++ Developer", description: "Embedded systems.", postedDaysAgo: 5},
	{id: "csharp", title: "C# Developer", description: "Web services.", postedDaysAgo: 1},
	{id: "dotnet", title: ".NET Engineer", description: "ASP services.", postedDaysAgo: 5},
	{id: "java", title: "Java Developer", description: "Backend services on the .NET of things.", postedDaysAgo: 1},
	{id: "sales-mkt", title: "Sales & Marketing Manager", description: "Grow the brand.", postedDaysAgo: 5},
	{id: "sales-exec", title: "Sales Executive", description: "Marketing support.", postedDaysAgo: 1},
	{id: "sw", title: "Afisa wa Mauzo na Masoko", description: "Kazi Dar es Salaam.", postedDaysAgo: 5},
	{id: "fr", title: "Développeur Sénior à Kigali", description: "Équipe produit.", postedDaysAgo: 5},
	{id: "fr-com", title: "Chargé de Communication", description: "Rédaction, Développeur web.", postedDaysAgo: 1},
}

func searchSlugs(t *testing.T, h http.HandlerFunc, q string) ([]string, int) {
	t.Helper()
	var got struct {
		Results []searchResult `json:"results"`
		Total   int            `json:"total"`
	}
	target := "/api/search?limit=50&q=" + url.QueryEscape(q)
	require.Equal(t, http.StatusOK, getJSON(t, h, target, &got), "q=%q", q)
	slugs := make([]string, 0, len(got.Results))
	for _, r := range got.Results {
		slugs = append(slugs, r.Slug)
	}
	return slugs, got.Total
}

// TestSearch_PastedTitlesAndSymbols is the regression for a pasted title
// that missed its own listing: websearch_to_tsquery read " - Kansai" as
// NOT kansai. The query is plain text now, and the relevance order puts the
// listing with that exact title (or containing the text verbatim) first.
func TestSearch_PastedTitlesAndSymbols(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	seedListings(t, ctx, db, pastedTitleFixture)
	h := searchHandler(jm, nil, nil)

	cases := []struct {
		name, q, first string
	}{
		{"exact title with dash and parentheses", "Solutions Architect (Pre-sales) - Kansai Region", "sa-kansai"},
		{"exact title, other case and spacing", "  solutions ARCHITECT (pre-sales)   -   kansai region ", "sa-kansai"},
		{"dash before a word is not exclusion", "Solutions Architect -Kansai", "sa-kansai"},
		{"quotes and or are plain text", `"Solutions Architect" or "Kansai Region"`, "sa-kansai"},
		{"short form still matches", "Solutions Architect Kansai", "sa-kansai"},
		{"C++", "C++", "cpp"},
		{"C++ with a word", "C++ Developer", "cpp"},
		{"C#", "C#", "csharp"},
		{".NET", ".NET", "dotnet"},
		{"ampersand", "Sales & Marketing", "sales-mkt"},
		{"Swahili", "Afisa wa Mauzo", "sw"},
		{"French accents", "Développeur Sénior", "fr"},
		{"French accents, full title", "Développeur Sénior à Kigali", "fr"},
		{"French elision words", "Chargé de Communication", "fr-com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			slugs, total := searchSlugs(t, h, tc.q)
			require.NotEmpty(t, slugs, "q=%q matched nothing", tc.q)
			require.Equal(t, tc.first, slugs[0], "q=%q ranked %v", tc.q, slugs)
			require.Equal(t, len(slugs), total)
		})
	}

	t.Run("titles containing the text verbatim rank before word matches", func(t *testing.T) {
		slugs, _ := searchSlugs(t, h, "Solutions Architect (Pre-sales)")
		require.GreaterOrEqual(t, len(slugs), 4, "%v", slugs)
		require.ElementsMatch(t, []string{"sa-kansai", "sa-tokyo"}, slugs[:2])
	})

	t.Run("every Solutions Architect title still matches the pasted title's words", func(t *testing.T) {
		slugs, _ := searchSlugs(t, h, "Solutions Architect (Pre-sales) - Kansai Region")
		require.Contains(t, slugs, "sa-tokyo") // Kansai in the body
		require.Contains(t, slugs, "sa-senior")
	})

	t.Run("empty and symbol-only queries list everything", func(t *testing.T) {
		for _, q := range []string{"", "   ", "()", " - ", `""`, "&"} {
			slugs, total := searchSlugs(t, h, q)
			require.Equal(t, len(pastedTitleFixture), total, "q=%q", q)
			require.Len(t, slugs, len(pastedTitleFixture), "q=%q", q)
		}
	})

	t.Run("NUL and invalid UTF-8 do not reach PostgreSQL", func(t *testing.T) {
		for _, q := range []string{"C++\x00Developer", "C++\xffDeveloper"} {
			slugs, _ := searchSlugs(t, h, q)
			require.NotEmpty(t, slugs, "q=%q", q)
			require.Equal(t, "cpp", slugs[0], "q=%q", q)
		}
	})

	t.Run("a very long query is capped, not rejected", func(t *testing.T) {
		long := strings.Repeat("Solutions Architect (Pre-sales) - Kansai Region ", 400)
		slugs, _ := searchSlugs(t, h, long)
		require.NotEmpty(t, slugs)
		require.Equal(t, "sa-kansai", slugs[0])

		// Past the cap the words are dropped, so a long paste of unrelated
		// text does not error either.
		slugs, total := searchSlugs(t, h, strings.Repeat("zzqx ", 5000))
		require.Empty(t, slugs)
		require.Zero(t, total)
	})

	t.Run("cursor paging over the graded title order", func(t *testing.T) {
		var seen []string
		after := ""
		for range 10 {
			page, err := jm.SearchPage(ctx, searchRequest{
				Q: "Solutions Architect Region", Sort: "relevance", Limit: 1, After: after,
			})
			require.NoError(t, err)
			for _, j := range page.Hits {
				seen = append(seen, j.Slug)
			}
			if page.Next == "" {
				break
			}
			after = page.Next
		}
		all, _ := searchSlugs(t, h, "Solutions Architect Region")
		require.Equal(t, all, seen)
	})
}
