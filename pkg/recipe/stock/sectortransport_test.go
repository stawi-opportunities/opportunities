package stock

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// runPass runs one whole pass of rec against src, unpaced.
func runPass(t *testing.T, rec recipe.Recipe, src domain.Source) ([]domain.ExternalOpportunity, string) {
	t.Helper()
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	var all []domain.ExternalOpportunity
	st := recipe.PageState{}
	for range 50 {
		items, _, _, next, done, err := e.Page(context.Background(), src, st)
		require.NoError(t, err)
		all = append(all, items...)
		if done {
			return all, e.Truncation()
		}
		st = next
	}
	t.Fatal("the pass did not end")
	return nil, ""
}

// Aviation Job Search (aviationjobsearch.com, 2026-12-04): a worldwide
// aviation board (about 340 live jobs: pilots, cabin crew, engineers,
// ground and baggage staff) whose job sitemap lists every job and whose
// job pages carry JobPosting JSON-LD. The three pages are real. The
// address is split over locality, region and country, any of them null,
// so the location is the three joined; the salary its pages print ("1"
// to "2" a year) is a placeholder and is not read.
func TestAviationJobSearchRecipeOnRealPages(t *testing.T) {
	pages := map[string]string{
		"/jobs/aircraft-maintenance-engineers/b1-licensed-engineer/caa-flying-spanner-b747-cf6-by-aeropeople-5mfsFi-619279":                               "testdata/aviationjobsearch-detail-gb.html",
		"/jobs/ground-crew/baggage-handler/spur-agent-baggage-hall-by-dnata-MFjHgt-651534":                                                                "testdata/aviationjobsearch-detail-dnata.html",
		"/jobs/aircraft-maintenance-engineers/b1-licensed-engineer/b1-b2-licensed-engineer-a320-ceo-neo-or-a300-by-first-people-solutions-limited-648081": "testdata/aviationjobsearch-detail-hu.html",
	}
	var srv *httptest.Server
	var mu sync.Mutex
	var fetched []string
	mux := http.NewServeMux()
	mux.HandleFunc("/en-GB/sitemap/jobs.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
		for p := range pages {
			_, _ = fmt.Fprintf(w, `<url><loc>%s%s</loc><lastmod>2026-11-20T11:53:17+00:00</lastmod></url>`, srv.URL, p)
		}
		_, _ = fmt.Fprint(w, `</urlset>`)
	})
	mux.HandleFunc("/jobs/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fetched = append(fetched, r.URL.Path)
		mu.Unlock()
		file, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile(file) //nolint:gosec // repo fixture
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(b)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := Get("aviationjobsearch")
	require.NotNil(t, rec)
	assert.Empty(t, rec.List.LocationFilter, "a worldwide sector board: no market filter")
	items, trunc := runPass(t, *rec, domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}})
	assert.Empty(t, trunc, "the whole job sitemap was read")
	assert.Len(t, fetched, 3, "every job page read once")
	require.Len(t, items, 3)

	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.Title] = it
		assert.Greater(t, len(it.Description), 200, it.Title)
		assert.NotContains(t, it.Description, "<p>", it.Title)
		assert.True(t, strings.HasPrefix(it.ApplyURL, srv.URL+"/jobs/"), it.ApplyURL)
		assert.Zero(t, it.AmountMax, "the placeholder salary is not read")
		require.NotNil(t, it.Deadline, it.Title)
		require.NotNil(t, it.PostedAt, it.Title)
	}

	gb := by["CAA Flying Spanner B747 CF6"]
	assert.Equal(t, "Aeropeople Ltd", gb.IssuingEntity)
	assert.Equal(t, "United Kingdom", gb.LocationText)
	require.NotNil(t, gb.AnchorLocation)
	assert.Equal(t, "GB", gb.AnchorLocation.Country)
	assert.Equal(t, "2026-12-20", gb.Deadline.Format("2006-01-02"))
	assert.Equal(t, "2026-11-20", gb.PostedAt.Format("2006-01-02"))

	dnata := by["SPUR agent (Baggage Hall)"]
	assert.Equal(t, "dnata", dnata.IssuingEntity)
	assert.Equal(t, "Heathrow Airport, Greater London, England", dnata.LocationText)
	require.NotNil(t, dnata.AnchorLocation)
	assert.Equal(t, "GB", dnata.AnchorLocation.Country)

	hu := by["B1/ B2 Licensed Engineer - A320/ A300"]
	assert.Equal(t, "Budapest, Hungary", hu.LocationText)
	require.NotNil(t, hu.AnchorLocation)
	assert.Equal(t, "HU", hu.AnchorLocation.Country)
	assert.Equal(t, "2026-12-12", hu.Deadline.Format("2006-01-02"))
}

// amazonAfricaCodes are the ISO 3166-1 alpha-3 codes of the African
// countries the Amazon Jobs recipe asks for.
var amazonAfricaCodes = strings.Fields(`DZA AGO BEN BWA BFA BDI CMR CPV CAF TCD COM COD COG CIV DJI EGY GNQ
ERI SWZ ETH GAB GMB GHA GIN GNB KEN LSO LBR LBY MDG MWI MLI MRT MUS MAR MOZ NAM NER NGA RWA STP SEN SYC
SLE SOM ZAF SSD SDN TZA TGO TUN UGA ZMB ZWE`)

// Amazon Jobs (amazon.jobs, 2026-12-04): its own search page reads
// /en/search.json, 100 jobs a request from an offset. Amazon's board holds
// tens of thousands of national hourly and corporate jobs, so the recipe
// asks only for the African countries (145 jobs on the day: Egypt 89,
// South Africa 54, Kenya 1, Morocco 1) and keeps the Africa filter as a
// second check. The fixtures are the real first two pages, trimmed to
// eight jobs, and the real empty third page: the empty page past the first
// ends the pass as ambiguous, as for every page_param recipe.
func TestAmazonJobsAfricaRecipeOnTheRealAPI(t *testing.T) {
	pages := map[string]string{
		"0":   "testdata/amazon-jobs-africa-offset0.json",
		"100": "testdata/amazon-jobs-africa-offset100.json",
		"200": "testdata/amazon-jobs-africa-offset200.json",
	}
	var mu sync.Mutex
	var offsets []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/en/search.json" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if !assert.ElementsMatch(t, amazonAfricaCodes, q["normalized_country_code[]"]) ||
			!assert.Equal(t, "100", q.Get("result_limit")) || !assert.Equal(t, "recent", q.Get("sort")) {
			http.Error(w, "unexpected query", http.StatusBadRequest)
			return
		}
		mu.Lock()
		offsets = append(offsets, q.Get("offset"))
		mu.Unlock()
		file, ok := pages[q.Get("offset")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile(file) //nolint:gosec // repo fixture
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := Get("amazon-jobs-africa")
	require.NotNil(t, rec)
	assert.Equal(t, "africa", rec.List.LocationFilter)
	assert.Equal(t, 2000, rec.List.Pagination.DelayMs)
	items, trunc := runPass(t, *rec, domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}})
	assert.Equal(t, []string{"0", "100", "200"}, offsets, "offset-paged, 100 a page")
	assert.Equal(t, recipe.TruncatedAmbiguousEnd, trunc)
	require.Len(t, items, 8)

	countries := map[string]int{}
	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.ApplyURL] = it
		assert.Equal(t, "Amazon", it.IssuingEntity)
		require.NotNil(t, it.AnchorLocation, it.Title)
		countries[it.AnchorLocation.Country]++
		require.NotNil(t, it.PostedAt, it.Title)
		assert.NotContains(t, it.Description, "<br", it.Title)
	}
	assert.Equal(t, map[string]int{"EG": 3, "ZA": 3, "KE": 1, "MA": 1}, countries)

	ke, ok := by[srv.URL+"/en/jobs/10567710/cloud-support-associate-internship-april-2027-start-support-engineering-support-engineering"]
	require.True(t, ok, "listed under its amazon.jobs page")
	assert.Equal(t, "Nairobi, KEN", ke.LocationText)
	assert.Equal(t, "KE", ke.AnchorLocation.Country)
	assert.Equal(t, "2026-10-02", ke.PostedAt.Format("2006-01-02"), "\"October  2, 2026\" (two spaces)")
	assert.Equal(t, "AWS Kenya Limited", ke.Attributes["legal_entity"])

	eg := by[srv.URL+"/en/jobs/10618802/operations-executive-otr-amazon-now-egypt"]
	assert.Equal(t, "Operations Executive OTR, Amazon Now - Egypt", eg.Title)
	assert.Contains(t, eg.Description, "customer-facing environment", "the basic qualifications are part of the description")
	assert.Equal(t, "full-time", eg.Attributes["employment_type"])
}
