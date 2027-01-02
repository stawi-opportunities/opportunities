package stock

import (
	"context"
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

// workListingPage serves a Work network listing page with one job tile, a
// featured-slot tile (which is not a job) and an optional next-page link.
func workListingPage(path, next string) string {
	nextLink := ""
	if next != "" {
		nextLink = `<a class="job-page-arrow" href="` + next + `" rel="next">Next</a>`
	}
	return `<!doctype html><html><body><div class="catalog-job-grid">` +
		`<a class="job-tile" href="` + path + `"><span class="job-tile-meta">Employer · Town</span><h3>Role</h3></a>` +
		`<a class="job-tile featured-slot" href="/post-a-job#featured"><h3>Featured job</h3></a>` +
		`</div><nav class="job-pagination">` + nextLink + `</nav></body></html>`
}

func workFixture(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file) //nolint:gosec // repo fixture
	require.NoError(t, err)
	return raw
}

// Each Work network site (Uganda, Tanzania, Rwanda) is read from its
// server-rendered job-tile listing and paginated by the next-page link. A
// detail page uses its JobPosting JSON-LD; a manual posting with no
// JobPosting (only a BreadcrumbList) falls back to the same stable page
// selectors (.job-detail-hero h1, .job-employer, .role-description). The
// featured-slot tile is not a listing.
func TestWorkBoardRecipesOnRealPages(t *testing.T) {
	cases := []struct {
		recipe, listing, prefix, fixture, country string
		title, employer, location, desc           string
		posted                                    bool
	}{
		{"work-ug", "/jobs", "/jobs", "work-ug-job.html", "UG",
			"Senior Nursing Officer", "Mpigi District Local Government", "Mpigi", "nursing work of the ward", true},
		{"work-tz", "/en/jobs/", "/en/jobs", "work-tz-job.html", "TZ",
			"Declaration Officer", "Mohammed Enterprises Tanzania LTD", "Dar es Salaam", "customs declarations", true},
		{"work-tz", "/en/jobs/", "/en/jobs", "work-tz-manual.html", "TZ",
			"Declaration Officer", "Alistair Group", "Dar es Salaam", "Prepare and submit import", false},
		{"work-rw", "/jobs", "/jobs", "work-rw-job.html", "RW",
			"Finance Assistant - Rwanda (Kigali)", "Raising The Village", "Kigali", "Finance Assistant", true},
	}
	require.NoError(t, LoadDir(repoDir))
	for _, tc := range cases {
		t.Run(tc.recipe+"/"+tc.fixture, func(t *testing.T) {
			detail := tc.prefix + "/" + strings.TrimSuffix(tc.fixture, ".html") + "/"
			var mu sync.Mutex
			var fetched []string
			mux := http.NewServeMux()
			mux.HandleFunc(tc.listing, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(workListingPage(detail, "")))
			})
			mux.HandleFunc(detail, func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				fetched = append(fetched, detail)
				mu.Unlock()
				_, _ = w.Write(workFixture(t, tc.fixture))
			})
			mux.HandleFunc("/post-a-job", func(w http.ResponseWriter, _ *http.Request) {
				t.Error("the featured-slot tile must not be fetched as a job")
				http.NotFound(w, nil)
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			rec := *Get(tc.recipe)
			rec.List.Pagination.DelayMs = 0
			e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
			src := domain.Source{BaseURL: srv.URL, Country: tc.country, Kinds: []string{"job"}}
			items, _, _, _, done, err := e.Page(context.Background(), src, recipe.PageState{})
			require.NoError(t, err)
			require.True(t, done)
			require.Len(t, items, 1)
			it := items[0]
			assert.Equal(t, tc.title, it.Title)
			assert.Equal(t, tc.employer, it.IssuingEntity)
			assert.Contains(t, it.Description, tc.desc)
			assert.Equal(t, srv.URL+detail, it.ApplyURL)
			assert.Equal(t, srv.URL+detail, it.SourceURL)
			require.NotNil(t, it.AnchorLocation)
			assert.Equal(t, tc.country, it.AnchorLocation.Country)
			assert.Contains(t, it.LocationText, tc.location)
			if tc.posted {
				require.NotNil(t, it.PostedAt)
				assert.False(t, it.PostedAt.IsZero())
			} else {
				assert.Nil(t, it.PostedAt, "a manual page has no posted date")
			}
			mu.Lock()
			assert.Equal(t, []string{detail}, fetched)
			mu.Unlock()
		})
	}
}

// The next-page link is followed: the page fragment (#job-results) is
// harmless, and the crawl reads both pages' job tiles.
func TestWorkBoardRecipeFollowsNextPage(t *testing.T) {
	require.NoError(t, LoadDir(repoDir))
	mux := http.NewServeMux()
	mux.HandleFunc("/en/jobs/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(workListingPage("/en/jobs/one/", "/en/jobs/page/2/#job-results")))
	})
	mux.HandleFunc("/en/jobs/page/2/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(workListingPage("/en/jobs/two/", "")))
	})
	mux.HandleFunc("/en/jobs/one/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(workFixture(t, "work-tz-job.html"))
	})
	mux.HandleFunc("/en/jobs/two/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(workFixture(t, "work-tz-manual.html"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	rec := *Get("work-tz")
	rec.List.Pagination.DelayMs = 0
	e := recipe.NewExecutor(&rec, recipe.NewHTTPFetcher(httpx.NewClient(5*time.Second, "opportunities-bot/2.0")))
	src := domain.Source{BaseURL: srv.URL, Country: "TZ", Kinds: []string{"job"}}
	var all []domain.ExternalOpportunity
	st := recipe.PageState{}
	for range 5 {
		items, _, _, next, done, err := e.Page(context.Background(), src, st)
		require.NoError(t, err)
		all = append(all, items...)
		if done {
			break
		}
		st = next
	}
	require.Len(t, all, 2)
	issuers := []string{all[0].IssuingEntity, all[1].IssuingEntity}
	assert.ElementsMatch(t, []string{"Mohammed Enterprises Tanzania LTD", "Alistair Group"}, issuers)
	assert.Empty(t, e.Truncation(), "the pagination ended naturally")
}
