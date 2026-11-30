package stock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Opportunities for Young Kenyans (2026-11-30): nine real posts from its
// WordPress REST API, newest first. Its robots.txt asks for a 120s
// Crawl-delay, so a pass is one request for the newest 100 posts: a window,
// never reconciled. Employers come from the post titles; a title naming
// none ("DTB Graduate Management Trainee Program Open") gives no employer
// (the accept gate refuses it). The same advert posted twice on one day
// (the Australian High Commission's) is listed once, under its older post.
func TestOpportunitiesForYoungKenyansRecipeOnRealPosts(t *testing.T) {
	body, err := os.ReadFile("testdata/oyk-posts.json")
	require.NoError(t, err)
	var query map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wp-json/wp/v2/posts" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.Query()
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := *Get("opportunitiesforyoungkenyans")
	require.Equal(t, 120000, rec.List.Pagination.DelayMs, "the site's Crawl-delay is 120s")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(),
		domain.Source{BaseURL: srv.URL, Country: "KE", Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	assert.True(t, done, "one request a pass")
	assert.Equal(t, "feed_window", e.Truncation())
	assert.Equal(t, "100", query["per_page"][0])
	assert.Contains(t, query["categories_exclude"][0], "75", "shortlists are not jobs")

	byID := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		byID[it.ApplyURL] = it
		assert.Equal(t, "KE", it.AnchorLocation.Country)
		require.NotNil(t, it.PostedAt, it.ApplyURL)
		assert.Greater(t, len(it.Description), 200, it.ApplyURL)
	}
	require.Len(t, items, 8, "nine posts, one repost")

	const base = "https://opportunitiesforyoungkenyans.co.ke/2026/"
	cases := map[string]string{
		"11/30/4-vacancies-open-at-save-the-children-11/":                                        "Save the Children",
		"11/30/7-vacancies-open-at-sbm-bank-4/":                                                  "SBM Bank",
		"11/30/safaricom-hiring-manager-digital-it-audit-in-nairobi-apply-by-4-december-2026/":   "Safaricom",
		"11/30/u-s-embassy-nairobi-hiring-carpentry-maintenance-worker-carpenter-december-2026/": "U.S. Embassy Nairobi",
		"11/26/equity-bank-announces-5-job-vacancies-in-kenya-november-december-2026/":           "Equity Bank",
		"11/26/australian-high-commission-nairobi-hiring-senior-visa-processing-officers/":       "Australian High Commission, Nairobi",
		"11/28/dtb-graduate-management-trainee-program-open/":                                    "",
	}
	for path, employer := range cases {
		it, ok := byID[base+path]
		require.Truef(t, ok, "%s listed", path)
		assert.Equal(t, employer, it.IssuingEntity, path)
	}
	assert.NotContains(t, byID, base+"11/26/australian-high-commission-nairobi-hiring-senior-visa-processing-officers-2/",
		"the later copy of the repost")
	assert.Equal(t, "Safaricom Hiring Manager, Digital IT Audit in Nairobi – Apply by 4 December 2026",
		byID[base+"11/30/safaricom-hiring-manager-digital-it-audit-in-nairobi-apply-by-4-december-2026/"].Title)
}
