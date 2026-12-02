package stock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// rehost serves a recorded board on a test server: every absolute link to
// the board's own host points at the server instead.
func rehost(t *testing.T, file, host, base string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file) //nolint:gosec // repo fixture
	require.NoError(t, err)
	return []byte(strings.ReplaceAll(string(raw), host, base))
}

var ldJSON = regexp.MustCompile(`(?s)<script[^>]*ld\+json[^>]*>.*?</script>`)

// Corporate Staffing (2026-11-30): its listing's first page, a detail page
// whose JSON-LD title is stale (the h1 is right), and one with no JSON-LD
// at all, whose employer, location and dates come from the page's
// labelled lines. The listing is a window of the newest posts: never a
// complete pass.
func TestCorporateStaffingRecipeOnRealPages(t *testing.T) {
	const host = "https://www.corporatestaffing.co.ke"
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/jobs/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/jobs/" {
			http.NotFound(w, r) // page 2: the pass ends there
			return
		}
		_, _ = w.Write(rehost(t, "cs-list.html", host, srv.URL))
	})
	mux.HandleFunc("/job/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "bancassurance"):
			_, _ = w.Write(ldJSON.ReplaceAll(rehost(t, "cs-detail-kcb.html", host, srv.URL), nil))
		default:
			_, _ = w.Write(rehost(t, "cs-detail.html", host, srv.URL))
		}
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := *Get("corporatestaffing-co-ke")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	src := domain.Source{BaseURL: srv.URL, Country: "KE", Kinds: []string{"job"}}
	items, _, _, _, _, err := e.Page(context.Background(), src, recipe.PageState{})
	require.NoError(t, err)
	require.Len(t, items, 40, "every job on the page")
	assert.Equal(t, "feed_window", e.Truncation())

	var sawKCB bool
	for _, it := range items {
		require.NotNil(t, it.Deadline, it.SourceURL)
		assert.Equal(t, "2026-12-04", it.Deadline.Format("2006-01-02"))
		assert.Equal(t, "KE", it.AnchorLocation.Country)
		assert.Equal(t, "Nairobi", it.LocationText)
		if strings.Contains(it.SourceURL, "bancassurance") {
			sawKCB = true
			assert.Equal(t, "Bancassurance Corporate Relationship Manager Job KCB Bank", it.Title)
			assert.Equal(t, "KCB Bank", it.IssuingEntity, "from the Employer: line")
			assert.Greater(t, len(it.Description), 500)
			require.NotNil(t, it.PostedAt)
			assert.Equal(t, "2026-11-30", it.PostedAt.Format("2006-01-02"))
			continue
		}
		assert.Equal(t, "Category Manager DMarts Job Glovo", it.Title, "the h1, not the stale JSON-LD title")
		assert.Equal(t, "Glovo", it.IssuingEntity)
	}
	assert.True(t, sawKCB)
}

// Jobweb Kenya's homepage lists its 21 newest jobs; the recipe follows
// each /jobs/<slug>/ link once, plus the two other links under /jobs/ (the
// next page and a tag), which give no listing and which the detail
// pattern marks as not a job page, then reads the second listing page
// (here empty) and stops there: two pages per pass. Its pass is a window.
func TestJobwebKenyaRecipeListsTheNewestJobs(t *testing.T) {
	const host = "https://jobwebkenya.com"
	var srv *httptest.Server
	var mu = make(chan struct{}, 1)
	mu <- struct{}{}
	var details []string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write(rehost(t, "jw-home.html", host, srv.URL))
			return
		}
		<-mu
		details = append(details, r.URL.Path)
		mu <- struct{}{}
		if !regexp.MustCompile(`^/jobs/[^/]+/$`).MatchString(r.URL.Path) {
			_, _ = w.Write([]byte(`<html><body>a list of jobs</body></html>`))
			return
		}
		_, _ = w.Write([]byte(`<html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Legal Counsel at NCBA Group","description":"<p>The new NCBA has harnessed the power of both NIC and CBA to create a bank that brings together the best of both worlds.</p>","datePosted":"2026-11-30T12:41:52","validThrough":"2026-12-10T00:00:00","hiringOrganization":{"@type":"Organization","name":"NCBA Group"},"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Nairobi"}}}</script></head><body><h1 class="title">Legal Counsel at NCBA Group</h1></body></html>`))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	require.NoError(t, LoadDir(repoDir))
	rec := *Get("jobwebkenya")
	require.Equal(t, 60000, rec.List.Pagination.DelayMs, "Jobweb asks for a 60s Crawl-delay")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	var (
		items    []domain.ExternalOpportunity
		unusable []connectors.UnusablePage
	)
	st := recipe.PageState{}
	for range 5 {
		page, _, _, next, done, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, st)
		require.NoError(t, err)
		items = append(items, page...)
		unusable = append(unusable, e.UnusablePages()...)
		if done {
			break
		}
		st = next
	}
	assert.Equal(t, "feed_window", e.Truncation())
	require.Len(t, details, 24, "21 jobs, the tag and next-page links, and the second listing page")
	assert.Contains(t, details, "/jobs/page/2/")
	assert.Contains(t, details, "/job-tag/jobs/")
	require.Len(t, items, 21)
	require.Len(t, unusable, 2)
	for _, u := range unusable {
		assert.True(t, u.NotDetail, u.URL)
	}
	assert.Equal(t, "NCBA Group", items[0].IssuingEntity)
	assert.Equal(t, "KE", items[0].AnchorLocation.Country)
	require.NotNil(t, items[0].Deadline)
}
