//go:build integration

package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// pastedTitleFixture holds a listing whose title people paste whole, decoys
// that share most of its words, and titles whose meaning sits in symbols or
// accents.
var pastedTitleFixture = []fixtureListing{
	{id: "sa-kansai", title: "Solutions Architect (Pre-sales) - Kansai Region", description: "Customer workshops.", postedDaysAgo: 9},
	// Scores above sa-kansai on text alone, so only the exact-title rank
	// puts sa-kansai first.
	{id: "sa-kansai-sr", title: "Senior Solutions Architect (Pre-sales) - Kansai Region",
		description: "Pre-sales Solutions Architect for the Kansai Region. Kansai Region pre-sales: Solutions Architect.", postedDaysAgo: 1},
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
	// "nurse" and "ai" sit inside other words; ILIKE alone would rank
	// these titles as containing the query.
	{id: "rn", title: "Registered Nurse", description: "Ward care.", postedDaysAgo: 9},
	{id: "nursing", title: "Nursing Officer", description: "Ward rounds.", postedDaysAgo: 9},
	{id: "nursery", title: "Nursery Teacher", description: "Works with the school nurse.", postedDaysAgo: 1},
	{id: "ai-eng", title: "AI Engineer", description: "Models.", postedDaysAgo: 9},
	{id: "maint", title: "Maintenance Technician", description: "Uses AI diagnostics.", postedDaysAgo: 1},
	{id: "hr-off", title: "HR Officer", description: "People operations.", postedDaysAgo: 9},
	{id: "shrubs", title: "Three Shrubs Gardener", description: "Reports to HR.", postedDaysAgo: 1},
	// "it" and "or" are english stop words.
	{id: "it-support", title: "IT Support Officer", description: "Helpdesk.", postedDaysAgo: 9},
	{id: "head-it", title: "Head of IT", description: "Infrastructure.", postedDaysAgo: 9},
	{id: "submit", title: "Submittals Clerk", description: "Submit it on time, it is support work.", postedDaysAgo: 1},
	{id: "remote-dev", title: "Remote Developer", description: "Is it remote? Fully.", postedDaysAgo: 9},
	{id: "fixer", title: "Operations Fixer", description: "Get things done.", postedDaysAgo: 9},
	{id: "counter", title: "Stock Counter", description: "Make every unit count.", postedDaysAgo: 9},
	{id: "or-nurse", title: "OR Nurse (Theatre)", description: "Scrub nurse.", postedDaysAgo: 9},
	{id: "nbsp", title: "Senior\u00a0Data \u00a0 Engineer", description: "Pipelines.", postedDaysAgo: 9},
	{id: "data-eng", title: "Data Engineer, Senior", description: "Pipelines.", postedDaysAgo: 1},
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
		{"exact title with a no-break space", "Solutions\u00a0Architect (Pre-sales) - Kansai Region", "sa-kansai"},
		{"title with no-break spaces, typed with plain ones", "Senior Data Engineer", "nbsp"},
		{"ai", "ai", "ai-eng"},
		{"hr", "hr", "hr-off"},
		{"it, lower case first word", "it support", "it-support"},
		{"OR theatre", "OR Nurse", "or-nurse"},
		{"or between words stays a conjunction", "Sales or Marketing", "sales-mkt"},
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

	t.Run("operators are plain text", func(t *testing.T) {
		for _, q := range []string{
			"Solutions Architect -Kansai",
			`"Solutions Architect" or "Kansai Region"`,
			"Solutions Architect Kansai",
		} {
			slugs, _ := searchSlugs(t, h, q)
			require.Contains(t, slugs, "sa-kansai", "q=%q", q)
		}
	})

	t.Run("a location does not cost a pasted title its exact rank", func(t *testing.T) {
		var got struct {
			Results []searchResult `json:"results"`
		}
		target := "/api/search?q=" + url.QueryEscape("Solutions Architect (Pre-sales) - Kansai Region") + "&l=Kansai"
		require.Equal(t, http.StatusOK, getJSON(t, h, target, &got))
		require.NotEmpty(t, got.Results)
		require.Equal(t, "sa-kansai", got.Results[0].Slug)
	})

	t.Run("substrings inside other words do not rank as the query", func(t *testing.T) {
		before := func(slugs []string, a, b string) {
			t.Helper()
			require.Contains(t, slugs, a)
			require.Contains(t, slugs, b)
			require.Less(t, slices.Index(slugs, a), slices.Index(slugs, b), "%s should rank before %s: %v", a, b, slugs)
		}
		slugs, _ := searchSlugs(t, h, "nurse")
		before(slugs, "nursing", "nursery")
		slugs, _ = searchSlugs(t, h, "ai")
		before(slugs, "ai-eng", "maint")
		slugs, _ = searchSlugs(t, h, "hr")
		before(slugs, "hr-off", "shrubs")
	})

	t.Run("a later lower-case it is the pronoun", func(t *testing.T) {
		for _, tc := range []struct{ q, want string }{
			{"is it remote", "remote-dev"},
			{"get it done", "fixer"},
			{"make it count", "counter"},
		} {
			slugs, _ := searchSlugs(t, h, tc.q)
			require.Contains(t, slugs, tc.want, "q=%q", tc.q)
		}
	})

	t.Run("IT matches the word in titles only", func(t *testing.T) {
		slugs, total := searchSlugs(t, h, "IT")
		require.ElementsMatch(t, []string{"it-support", "head-it"}, slugs)
		require.Equal(t, 2, total)
	})

	t.Run("titles containing the text verbatim rank before word matches", func(t *testing.T) {
		slugs, _ := searchSlugs(t, h, "Solutions Architect (Pre-sales)")
		require.GreaterOrEqual(t, len(slugs), 5, "%v", slugs)
		require.ElementsMatch(t, []string{"sa-kansai", "sa-kansai-sr", "sa-tokyo"}, slugs[:3])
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
		require.Contains(t, slugs, "sa-kansai")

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
				Q: "Solutions Architect Region", TitleQ: "Solutions Architect Region", Sort: "relevance", Limit: 1, After: after,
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
