package stock

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Accor's vacancies sitemap (6,789 jobs, 2026-11-30) names the hotel and
// city in each slug: only the African slugs are read. The Norfolk
// posting's country comes from the last part of its locality, and the
// 100-year validThrough Accor prints is not read as a deadline.
func TestAccorRecipeReadsOnlyAfricanSlugs(t *testing.T) {
	var hits []string
	srv := serveSite(t, map[string]string{
		"/global/en/job/front-office-supervisor-in-fairmont-the-norfolk-nairobi-kenya-jid-113082": "accor-detail-ke.html",
		"/global/en/job/chef-de-partie-in-sofitel-london-st-james-united-kingdom-jid-1":           "accor-detail-ke.html",
	})
	srv.Config.Handler = recordPaths(srv.Config.Handler, &hits)
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("accor-careers")
	rec.List.Endpoint = "/sitemap.xml"
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, e.Truncation())
	require.Len(t, items, 1)
	assert.Equal(t, "Front Office Supervisor", items[0].Title)
	assert.Equal(t, "KE", items[0].AnchorLocation.Country)
	assert.Equal(t, "Accor", items[0].IssuingEntity)
	assert.Nil(t, items[0].Deadline)
	for _, h := range hits {
		assert.NotContains(t, h, "london", "the London slug is never fetched")
	}
}

func recordPaths(next http.Handler, hits *[]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits = append(*hits, r.URL.Path)
		next.ServeHTTP(w, r)
	})
}
