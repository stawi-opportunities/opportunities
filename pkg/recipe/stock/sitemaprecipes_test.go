package stock

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// serveSite serves pages (path -> testdata file) and a sitemap listing
// them, the way a SuccessFactors career site publishes its jobs.
func serveSite(t *testing.T, pages map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<urlset>`)
		for p := range pages {
			_, _ = fmt.Fprintf(w, `<url><loc>%s%s</loc><lastmod>2026-11-28</lastmod></url>`, srv.URL, p)
		}
		_, _ = fmt.Fprint(w, `</urlset>`)
	})
	for p, file := range pages {
		if !filepath.IsAbs(file) {
			file = filepath.Join("testdata", file)
		}
		body, err := os.ReadFile(file) //nolint:gosec // repo fixture
		require.NoError(t, err)
		mux.HandleFunc(p, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	}
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func runSitemapRecipe(t *testing.T, name string, srv *httptest.Server) ([]domain.ExternalOpportunity, string) {
	t.Helper()
	require.NoError(t, LoadDir(repoDir))
	rec := Get(name)
	require.NotNil(t, rec, name)
	e := recipe.NewExecutor(rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}
	var all []domain.ExternalOpportunity
	st := recipe.PageState{}
	for range 10 {
		items, _, _, next, done, err := e.Page(context.Background(), src, st)
		require.NoError(t, err)
		all = append(all, items...)
		if done {
			break
		}
		st = next
	}
	return all, e.Truncation()
}

// Jhpiego's iCIMS site (2026-11-30): a Kigali posting is kept and a
// Baltimore one dropped by the Africa filter, with the pass complete. The
// one-year validThrough iCIMS prints on every posting is a placeholder,
// so no deadline is read.
func TestICIMSAfricaRecipeOnRealPages(t *testing.T) {
	srv := serveSite(t, map[string]string{
		"/jobs/8347/consultancy-to-develop-a-malaria-epidemic-preparedness-and-response-guidelines/job": "icims-jhpiego-rw.html",
		"/jobs/8732/global-talent-acquisition-manager/job":                                              "icims-jhpiego-us.html",
	})
	items, trunc := runSitemapRecipe(t, "icims-sitemap-africa", srv)
	assert.Empty(t, trunc)
	require.Len(t, items, 1)
	it := items[0]
	assert.Equal(t, "Consultancy to Develop a Malaria Epidemic Preparedness and Response Guidelines", it.Title)
	assert.Equal(t, "Jhpiego", it.IssuingEntity)
	assert.Equal(t, "RW", it.AnchorLocation.Country)
	assert.Equal(t, "Kigali", it.LocationText)
	assert.Nil(t, it.Deadline)
	require.NotNil(t, it.PostedAt)
}

// An iCIMS posting whose location is the "UNAVAILABLE" placeholder takes
// its country from the page title ("… in Kigali | Careers at Rwanda"), so
// the Africa filter keeps it.
func TestICIMSPlaceholderLocationFallsBackToTheTitle(t *testing.T) {
	raw, err := os.ReadFile("testdata/icims-jhpiego-rw.html")
	require.NoError(t, err)
	page := strings.NewReplacer(`"addressCountry":"RW"`, `"addressCountry":"UNAVAILABLE"`,
		`"addressLocality":"Kigali"`, `"addressLocality":"UNAVAILABLE"`).Replace(string(raw))
	require.NotEqual(t, string(raw), page)
	file := filepath.Join(t.TempDir(), "unavailable.html")
	require.NoError(t, os.WriteFile(file, []byte(page), 0o600))
	srv := serveSite(t, map[string]string{"/jobs/8347/consultancy/job": file})
	items, trunc := runSitemapRecipe(t, "icims-sitemap-africa", srv)
	assert.Empty(t, trunc)
	require.Len(t, items, 1)
	assert.Equal(t, "RW", items[0].AnchorLocation.Country)
}

// The title fallback reads only the " in <Place> |" segment: a placeholder
// location under a title such as "Manager, HR" (HR is also Croatia's
// code) names no country, so the Africa filter drops the posting rather
// than reading the job title as a place.
func TestICIMSTitleFallbackReadsOnlyThePlace(t *testing.T) {
	raw, err := os.ReadFile("testdata/icims-jhpiego-rw.html")
	require.NoError(t, err)
	title := "Consultancy to Develop a Malaria Epidemic Preparedness and Response Guidelines in Kigali | Careers at Rwanda"
	require.Contains(t, string(raw), title)
	page := strings.NewReplacer(`"addressCountry":"RW"`, `"addressCountry":"UNAVAILABLE"`,
		`"addressLocality":"Kigali"`, `"addressLocality":"UNAVAILABLE"`,
		title, "Programme Manager, HR | Careers at Jhpiego").Replace(string(raw))
	file := filepath.Join(t.TempDir(), "hr.html")
	require.NoError(t, os.WriteFile(file, []byte(page), 0o600))
	srv := serveSite(t, map[string]string{"/jobs/9000/programme-manager-hr/job": file})
	items, trunc := runSitemapRecipe(t, "icims-sitemap-africa", srv)
	assert.Empty(t, trunc)
	assert.Empty(t, items, "no country can be told, so the Africa filter drops it")
}
