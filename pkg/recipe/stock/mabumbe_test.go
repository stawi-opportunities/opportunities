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

// fetchLog records the paths a test server answered.
type fetchLog struct {
	mu    sync.Mutex
	paths []string
}

func (l *fetchLog) add(p string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.paths = append(l.paths, p)
}

func (l *fetchLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.paths...)
}

// runMabumbe runs one whole pass of the stock recipe, unpaced.
func runMabumbe(t *testing.T, srv *httptest.Server) ([]domain.ExternalOpportunity, string) {
	t.Helper()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("mabumbe-jobs")
	require.Equal(t, 2000, rec.List.Pagination.DelayMs)
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	src := domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}
	var all []domain.ExternalOpportunity
	st := recipe.PageState{}
	for range 100 {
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

// mabumbeSite serves a Yoast index like jobs.mabumbe.com's (2026-12-02):
// job sitemaps (mafvacancy-sitemap, -sitemap2, …) beside company, page and
// government-circular sitemaps. The two job pages are real; every other
// /jobs/ URL answers the Kenyan page, and failing answers 500.
func mabumbeSite(t *testing.T, extraJobs int, failing string) (*httptest.Server, *fetchLog) {
	t.Helper()
	ke, err := os.ReadFile("testdata/mabumbe-detail-ke.html")
	require.NoError(t, err)
	ug, err := os.ReadFile("testdata/mabumbe-detail-ug.html")
	require.NoError(t, err)
	var srv *httptest.Server
	fetched := &fetchLog{}
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap_index.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<sitemapindex>`)
		for _, s := range []string{"page-sitemap", "noo_company-sitemap", "mafvacancy-sitemap", "mafvacancy-sitemap2", "government-jobs-sitemap"} {
			_, _ = fmt.Fprintf(w, `<sitemap><loc>%s/%s.xml</loc></sitemap>`, srv.URL, s)
		}
		_, _ = fmt.Fprint(w, `</sitemapindex>`)
	})
	urlset := func(paths ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `<urlset>`)
			for _, p := range paths {
				_, _ = fmt.Fprintf(w, `<url><loc>%s%s</loc><lastmod>2026-12-02T06:26:10+00:00</lastmod></url>`, srv.URL, p)
			}
			_, _ = fmt.Fprint(w, `</urlset>`)
		}
	}
	newest := []string{
		"/jobs/wash-officer-wajir-at-save-the-children-international-december-2026-d87b5e/",
		"/jobs/collections-interns-at-watu-credit-ltd-december-2026-9d3715/",
	}
	var older []string
	for i := range extraJobs {
		older = append(older, fmt.Sprintf("/jobs/older-post-%d/", i))
	}
	mux.HandleFunc("/mafvacancy-sitemap.xml", urlset(newest...))
	mux.HandleFunc("/mafvacancy-sitemap2.xml", urlset(older...))
	mux.HandleFunc("/page-sitemap.xml", urlset("/about-us/"))
	mux.HandleFunc("/noo_company-sitemap.xml", urlset("/companies/save-the-children/"))
	mux.HandleFunc("/government-jobs-sitemap.xml", urlset("/government-jobs/botswana/burs/"))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fetched.add(r.URL.Path)
		switch {
		case r.URL.Path == failing:
			http.Error(w, "boom", http.StatusInternalServerError)
		case strings.Contains(r.URL.Path, "watu-credit"):
			_, _ = w.Write(ug)
		case strings.HasPrefix(r.URL.Path, "/jobs/"):
			_, _ = w.Write(ke)
		default:
			http.NotFound(w, r)
		}
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, fetched
}

// Mabumbe jobs (TZ and pan-African, 2026-12-02): a Yoast index whose job
// sitemaps list some 9,500 posts, newest first, about 500 a day, each page
// with JobPosting JSON-LD. A pass reads only the job sitemaps and the
// newest 1,000 posts (max_pages 40 of 25), a window that is never
// reconciled: posts leave by their validThrough or MaxAge. The board's
// byline (" at <employer> <Month> <Year>") is dropped from the title; the
// country is the JSON-LD addressCountry.
func TestMabumbeRecipeOnRealPages(t *testing.T) {
	srv, fetched := mabumbeSite(t, 0, "")
	items, trunc := runMabumbe(t, srv)
	assert.Equal(t, recipe.TruncatedFeedWindow, trunc, "a window: never a complete pass")
	assert.ElementsMatch(t, []string{
		"/jobs/wash-officer-wajir-at-save-the-children-international-december-2026-d87b5e/",
		"/jobs/collections-interns-at-watu-credit-ltd-december-2026-9d3715/",
	}, fetched.all(), "only job pages from the job sitemaps are read")
	require.Len(t, items, 2)
	by := map[string]int{}
	for i, it := range items {
		by[it.AnchorLocation.Country] = i
	}
	ke := items[by["KE"]]
	assert.Equal(t, "WASH Officer-Wajir", ke.Title)
	assert.Equal(t, "Save the Children International", ke.IssuingEntity)
	assert.Equal(t, "Kenya", ke.LocationText)
	require.NotNil(t, ke.Deadline)
	assert.Equal(t, "2026-12-08", ke.Deadline.Format("2006-01-02"))
	require.NotNil(t, ke.PostedAt)
	assert.Contains(t, ke.Description, "Wajir County")
	assert.NotContains(t, ke.Description, "<p>")

	ug := items[by["UG"]]
	assert.Equal(t, "Collections Interns", ug.Title)
	assert.Equal(t, "Watu Credit Ltd", ug.IssuingEntity)
}

// The window is the newest 1,000 posts: the older sitemaps are listed but
// their posts past max_pages are not read, and a job page that fails is a
// truncated pass all the same (the window never vouches for the board).
func TestMabumbeRecipeReadsOnlyTheNewestWindow(t *testing.T) {
	srv, fetched := mabumbeSite(t, 1100, "/jobs/older-post-3/")
	items, trunc := runMabumbe(t, srv)
	assert.Equal(t, recipe.TruncatedFeedWindow, trunc)
	require.NoError(t, LoadDir(repoDir))
	rec := Get("mabumbe-jobs")
	window := rec.List.Pagination.MaxPages * 25
	assert.Equal(t, 1000, window)
	distinct := map[string]bool{}
	for _, p := range fetched.all() {
		distinct[p] = true
	}
	assert.Equal(t, window, len(distinct), "the newest 1,000 posts, no more (a failing page is retried)")
	assert.True(t, distinct["/jobs/older-post-997/"])
	assert.False(t, distinct["/jobs/older-post-998/"])
	assert.Equal(t, window-1, len(items), "the failing page is skipped")
	assert.True(t, rec.WindowFeed(srv.URL))
}
