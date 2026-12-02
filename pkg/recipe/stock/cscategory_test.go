package stock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Corporate Staffing's driver category (2026-11-30): its first page lists
// 40 driver posts back to September, past the main listing's 5-page
// window, so the informal-heavy categories are read as window feeds of
// their own (three pages each). The source's base URL is the category
// page; detail pages are read with the main recipe's fields.
func TestCorporateStaffingCategoryRecipeOnARealPage(t *testing.T) {
	const host = "https://www.corporatestaffing.co.ke"
	const category = "/category/driver-jobs-in-kenya/"
	var srv *httptest.Server
	var listings []string
	mux := http.NewServeMux()
	mux.HandleFunc(category, func(w http.ResponseWriter, r *http.Request) {
		listings = append(listings, r.URL.Path)
		if r.URL.Path != category {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(rehost(t, "cs-category-driver.html", host, srv.URL))
	})
	mux.HandleFunc("/job/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(rehost(t, "cs-detail-driver.html", host, srv.URL))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := *Get("corporatestaffing-co-ke-category")
	require.Equal(t, 3, rec.List.Pagination.MaxPages)
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	src := domain.Source{BaseURL: srv.URL + category, Country: "KE", Kinds: []string{"job"}}
	items, _, _, next, done, err := e.Page(context.Background(), src, recipe.PageState{})
	require.NoError(t, err)
	assert.False(t, done, "page 2 follows")
	assert.Equal(t, "feed_window", e.Truncation())
	require.Equal(t, []string{category}, listings, "the category page itself, not /jobs/")
	require.Len(t, items, 40)
	for _, it := range items {
		assert.Equal(t, "Corporate Driver Job (40K)", it.Title)
		assert.Equal(t, "KE", it.AnchorLocation.Country)
		require.NotNil(t, it.Deadline)
		assert.Equal(t, "2026-12-07", it.Deadline.Format("2006-01-02"))
		assert.True(t, strings.HasPrefix(it.ApplyURL, srv.URL+"/job/"), it.ApplyURL)
	}

	// Page 2 answering 404 ends the slice with an error, never a complete pass.
	_, _, _, _, done, err = e.Page(context.Background(), src, next)
	require.Error(t, err)
	assert.True(t, done)
	assert.Equal(t, "feed_window", e.Truncation())
}
