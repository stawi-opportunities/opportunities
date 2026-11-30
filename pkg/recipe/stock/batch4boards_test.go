package stock

import (
	"context"
	"fmt"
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

// NGO Jobs in Africa (2026-11-30) is a WordPress (Yoast) board: the
// recipe reads its sitemap index, takes only /job/ URLs from the job
// sitemap (the company, type and location sitemaps name none), and reads
// each job page's microdata. The microdata's street address is a theme
// placeholder ("Abc road", "CF", "3201") and is not read; the country is
// the addressLocality ("Democratic Republic of the Congo"). A pass that
// read every job page is complete.
func TestNGOJobsInAfricaRecipeOnARealPage(t *testing.T) {
	page, err := os.ReadFile("testdata/ngojobsinafrica-detail.html")
	require.NoError(t, err)
	var srv *httptest.Server
	var fetched []string
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap_index.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%[1]s/noo_job-sitemap.xml</loc></sitemap>`+
			`<sitemap><loc>%[1]s/noo_company-sitemap1.xml</loc></sitemap><sitemap><loc>%[1]s/job_type-sitemap.xml</loc></sitemap></sitemapindex>`, srv.URL)
	})
	mux.HandleFunc("/noo_job-sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/job/coordination-specialist-gors/</loc><lastmod>2026-11-29T08:42:51+01:00</lastmod></url></urlset>`, srv.URL)
	})
	mux.HandleFunc("/noo_company-sitemap1.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/non-profit-organization/intersos/</loc></url></urlset>`, srv.URL)
	})
	mux.HandleFunc("/job_type-sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/job-type/consultancy/</loc></url></urlset>`, srv.URL)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fetched = append(fetched, r.URL.Path)
		if r.URL.Path != "/job/coordination-specialist-gors/" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(page)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	items, trunc := runSitemapRecipe(t, "ngojobsinafrica", srv)
	assert.Empty(t, trunc, "every job page read: complete")
	assert.Equal(t, []string{"/job/coordination-specialist-gors/"}, fetched, "only job pages are read")
	require.Len(t, items, 1)
	it := items[0]
	assert.Equal(t, "Coordination Specialist – GORS", it.Title)
	assert.Equal(t, "Non-Governmental Organisation (NGO)", it.IssuingEntity)
	require.NotNil(t, it.AnchorLocation)
	assert.Equal(t, "CD", it.AnchorLocation.Country)
	assert.Equal(t, "Democratic Republic of the Congo", it.LocationText)
	require.NotNil(t, it.Deadline)
	assert.Equal(t, "2026-12-12", it.Deadline.Format("2006-01-02"))
	assert.Contains(t, it.Description, "Tshopo Province")
	assert.NotContains(t, it.Description, "Abc road")
}

// Keejob (TN, 2026-11-30): its job sitemap lists every live offer and each
// page carries JobPosting JSON-LD. The country is the JSON-LD's own
// addressCountry field, never read out of a "City, CC" string.
func TestKeejobRecipeOnARealPage(t *testing.T) {
	srv := serveSite(t, map[string]string{"/offres-emploi/250510/junior-accountant/": "keejob-detail.html"})
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("keejob-tn")
	require.Equal(t, "/sitemap-jobs.xml", rec.List.Endpoint)
	rec.List.Endpoint = "/sitemap.xml"
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	items, _, _, _, done, err := e.Page(context.Background(),
		domain.Source{BaseURL: srv.URL, Country: "TN", Kinds: []string{"job"}}, recipe.PageState{})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, e.Truncation())
	require.Len(t, items, 1)
	it := items[0]
	assert.Equal(t, "Junior Accountant", it.Title)
	assert.Equal(t, "CALZEDONIA GROUP SPA - STE TAURUS", it.IssuingEntity)
	assert.Equal(t, "Monastir", it.LocationText)
	assert.Equal(t, "TN", it.AnchorLocation.Country)
	require.NotNil(t, it.Deadline)
	assert.Equal(t, "2026-12-30", it.Deadline.Format("2006-01-02"))
	require.NotNil(t, it.PostedAt)
	assert.Greater(t, len(it.Description), 300)
}
