package recipe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// A crawl reports whether it observed the whole board: complete only when
// pagination ended naturally and nothing was skipped. Anything else (a page
// cap, a skipped tenant or detail page, a cross-host next link) is truncated,
// and the reason says why. Source reconciliation acts only on complete crawls.

func apiJob(n int) string {
	return fmt.Sprintf(`{"title":"Job %d","description":"A description long enough to pass the fifty character minimum gate.","company":"X","apply":"https://x.io/%d","country":"KE"}`, n, n)
}

func apiRecipe(p Pagination) *Recipe {
	rec := func(path string) FieldExtractor { return FieldExtractor{From: []string{"record"}, JSONPath: path} }
	return &Recipe{
		Acquisition: "api",
		Kind:        KindRule{Mode: "source_default"},
		List:        ListRule{Mode: "api", Endpoint: "/api/jobs", ItemsPath: "$.jobs", Pagination: p},
		Detail: DetailRule{RecordSource: "record", Title: rec("$.title"), Description: rec("$.description"),
			IssuingEntity: rec("$.company"), ApplyURL: rec("$.apply"), AnchorCountry: rec("$.country")},
	}
}

// pagedAPI serves `pages` pages of one job each, then empty pages.
func pagedAPI(t *testing.T, pages int, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		n, _ := strconv.Atoi(req.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		if n >= 1 && n <= pages {
			_, _ = fmt.Fprintf(w, `{"jobs":[%s]}`, apiJob(n))
			return
		}
		_, _ = w.Write([]byte(`{"jobs":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runAPI(t *testing.T, srv *httptest.Server, p Pagination) ([]domain.ExternalOpportunity, *Executor, error) {
	t.Helper()
	src := jobSource()
	src.BaseURL = srv.URL
	e := NewExecutor(apiRecipe(p), httptestFetcher{client: srv.Client()})
	all, err := drain(t, e, src)
	return all, e, err
}

func TestCompleteness_PageParamWithoutMaxPagesCrawlsTheWholeBoard(t *testing.T) {
	var calls atomic.Int32
	srv := pagedAPI(t, 7, &calls)
	all, e, err := runAPI(t, srv, Pagination{Mode: "page_param", Param: "page"})
	require.NoError(t, err)
	assert.Len(t, all, 7, "an unset max_pages no longer stops after page 1")
	// An empty page past page 1 is the usual end of page_param, but a block
	// or challenge page looks the same: ambiguous, not complete.
	assert.Equal(t, TruncatedAmbiguousEnd, e.Truncation())
}

func TestCompleteness_MaxPagesCapIsTruncated(t *testing.T) {
	var calls atomic.Int32
	srv := pagedAPI(t, 7, &calls)
	all, e, err := runAPI(t, srv, Pagination{Mode: "page_param", Param: "page", MaxPages: 3})
	require.NoError(t, err)
	assert.Len(t, all, 3)
	assert.Equal(t, TruncatedMaxPages, e.Truncation())
}

func TestCompleteness_SafetyCapAppliesToHugeMaxPages(t *testing.T) {
	assert.Equal(t, DefaultMaxPages, effectiveMaxPages(Pagination{}))
	assert.Equal(t, MaxPagesCeiling, effectiveMaxPages(Pagination{MaxPages: 1_000_000}))
	assert.Equal(t, 3, effectiveMaxPages(Pagination{MaxPages: 3}))
}

// An endpoint that ignores the page parameter returns the same page again:
// the crawl stops at once instead of refetching it up to the page cap. Whether
// that page was the whole board is ambiguous, so it is not complete.
func TestCompleteness_EndpointIgnoringThePageParamStopsOnTheRepeat(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprintf(w, `{"jobs":[%s,%s]}`, apiJob(1), apiJob(2))
	}))
	t.Cleanup(srv.Close)
	_, e, err := runAPI(t, srv, Pagination{Mode: "page_param", Param: "page"})
	require.NoError(t, err)
	assert.EqualValues(t, 2, calls.Load())
	assert.Equal(t, TruncatedAmbiguousEnd, e.Truncation())
}

// A 429 that survived the HTTP client's retries ends the slice with an error
// (the run is yielded and retried later from this page), not a clean "done"
// that would make a partial crawl look complete.
func TestCompleteness_RateLimitDeepInPaginationIsAnErrorNotDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("page") == "1" {
			_, _ = fmt.Fprintf(w, `{"jobs":[%s]}`, apiJob(1))
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	all, _, err := runAPI(t, srv, Pagination{Mode: "page_param", Param: "page", MaxPages: 50})
	require.ErrorIs(t, err, ErrRateLimited)
	assert.Len(t, all, 1, "the pages before the 429 were delivered")
}

func TestCompleteness_SkippedTenantIsTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/boards/a/jobs", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprintf(w, `{"jobs":[%s]}`, apiJob(1)) })
	mux.HandleFunc("/boards/dead/jobs", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r := apiRecipe(Pagination{Mode: "none"})
	r.List.Endpoint = srv.URL + "/boards/{tenant}/jobs"
	r.List.Tenants = []string{"a", "dead"}
	src := jobSource()
	src.BaseURL = srv.URL
	e := NewExecutor(r, httptestFetcher{client: srv.Client()})
	_, err := drain(t, e, src)
	require.NoError(t, err)
	assert.Equal(t, TruncatedTenantFailed, e.Truncation())
}

func TestCompleteness_EmptyFirstPageIsComplete(t *testing.T) {
	var calls atomic.Int32
	srv := pagedAPI(t, 0, &calls)
	_, e, err := runAPI(t, srv, Pagination{Mode: "page_param", Param: "page"})
	require.NoError(t, err)
	assert.Empty(t, e.Truncation(), "an empty board (it observes nothing, so it never reconciles)")
}

// A single unpaginated API response is a window of the newest postings on
// feed-style boards (Jobicy answers count=50 of thousands), so it is not a
// complete pass: reconciling it hid live listings that merely aged out of
// the window.
func TestCompleteness_SingleResponseAPIIsNotComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"jobs":[%s]}`, apiJob(1))
	}))
	t.Cleanup(srv.Close)
	_, e, err := runAPI(t, srv, Pagination{Mode: "none"})
	require.NoError(t, err)
	assert.Equal(t, TruncatedUnpaginated, e.Truncation())
}

const ldDetail = `<html><head><script type="application/ld+json">{"title":"T","description":"A description long enough to clear the fifty character minimum requirement.","hiringOrganization":{"name":"ACME"},"url":"https://x.io/apply","jobLocation":{"address":{"addressCountry":"KE"}}}</script></head><body></body></html>`

func htmlRecipe(p Pagination) *Recipe {
	jl := func(path string) FieldExtractor { return FieldExtractor{From: []string{"json_ld"}, JSONPath: path} }
	return &Recipe{
		Acquisition: "selectors",
		Kind:        KindRule{Mode: "source_default"},
		List: ListRule{Mode: "selector", ItemSelector: "div.card",
			Link:       FieldExtractor{From: []string{"selector"}, Selector: "a.lnk", Attr: "href", Transform: []string{"absolute_url"}},
			Pagination: p},
		Detail: DetailRule{RecordSource: "json_ld", Title: jl("$.title"), Description: jl("$.description"),
			IssuingEntity: jl("$.hiringOrganization.name"), ApplyURL: jl("$.url"), AnchorCountry: jl("$.jobLocation.address.addressCountry")},
	}
}

func listing(details []string, next string) string {
	body := ""
	for _, d := range details {
		body += fmt.Sprintf(`<div class="card"><a class="lnk" href="%s">x</a></div>`, d)
	}
	if next != "" {
		body += fmt.Sprintf(`<a rel="next" href="%s">next</a>`, next)
	}
	return "<html><body>" + body + "</body></html>"
}

func runHTML(t *testing.T, mux *http.ServeMux, p Pagination) (*Executor, error) {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	src := jobSource()
	src.BaseURL = srv.URL + "/p1"
	e := NewExecutor(htmlRecipe(p), httptestFetcher{client: srv.Client()})
	_, err := drain(t, e, src)
	return e, err
}

var nextLink = FieldExtractor{From: []string{"selector"}, Selector: "a[rel=next]", Attr: "href", Transform: []string{"absolute_url"}}

func TestCompleteness_HTMLNextLinkEndIsComplete(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, listing([]string{"/d/1"}, "/p2")) })
	mux.HandleFunc("/p2", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, listing([]string{"/d/2"}, "")) })
	mux.HandleFunc("/d/", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
	e, err := runHTML(t, mux, Pagination{Mode: "next_link", Next: nextLink})
	require.NoError(t, err)
	assert.Empty(t, e.Truncation())
}

func TestCompleteness_HTMLCrossHostNextIsTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listing([]string{"/d/1"}, "https://elsewhere.example/p2"))
	})
	mux.HandleFunc("/d/", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
	e, err := runHTML(t, mux, Pagination{Mode: "next_link", Next: nextLink})
	require.NoError(t, err)
	assert.Equal(t, TruncatedCrossHostNext, e.Truncation())
}

func TestCompleteness_HTMLSkippedDetailIsTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listing([]string{"/d/1", "/d/broken"}, ""))
	})
	mux.HandleFunc("/d/1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
	mux.HandleFunc("/d/broken", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	e, err := runHTML(t, mux, Pagination{Mode: "next_link", Next: nextLink})
	require.NoError(t, err)
	assert.Equal(t, TruncatedDetailFetch, e.Truncation())
}

// A listing with no pagination rule shows one page of a board that may well
// have more: never treat it as the whole board.
func TestCompleteness_HTMLWithoutPaginationIsTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, listing([]string{"/d/1"}, "")) })
	mux.HandleFunc("/d/", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
	e, err := runHTML(t, mux, Pagination{Mode: "none"})
	require.NoError(t, err)
	assert.Equal(t, TruncatedUnpaginated, e.Truncation())
}

func sitemapServer(t *testing.T, jobs int, broken map[int]bool) (*httptest.Server, string) {
	t.Helper()
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		out := "<urlset>"
		for i := 1; i <= jobs; i++ {
			out += fmt.Sprintf("<url><loc>%s/job/%d</loc></url>", base, i)
		}
		_, _ = fmt.Fprint(w, out+"</urlset>")
	})
	mux.HandleFunc("/job/", func(w http.ResponseWriter, req *http.Request) {
		n, _ := strconv.Atoi(req.URL.Path[len("/job/"):])
		if broken[n] {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprint(w, ldDetail)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	base = srv.URL
	return srv, base
}

func sitemapRecipe(maxPages int) *Recipe {
	r := htmlRecipe(Pagination{MaxPages: maxPages})
	r.Acquisition = "structured_data"
	r.List = ListRule{Mode: "sitemap", Endpoint: "/sitemap.xml", LinkPattern: "/job/", Pagination: Pagination{MaxPages: maxPages}}
	return r
}

func TestCompleteness_Sitemap(t *testing.T) {
	cases := []struct {
		name     string
		jobs     int
		broken   map[int]bool
		maxPages int
		want     string
	}{
		{name: "every job page fetched: complete", jobs: 30},
		{name: "a job page failed: truncated", jobs: 30, broken: map[int]bool{27: true}, want: TruncatedDetailFetch},
		{name: "max_pages cut the sitemap short: truncated", jobs: 60, maxPages: 1, want: TruncatedMaxPages},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, base := sitemapServer(t, tc.jobs, tc.broken)
			src := domain.Source{BaseURL: base, Kinds: []string{"job"}}
			e := NewExecutor(sitemapRecipe(tc.maxPages), httptestFetcher{client: srv.Client()})
			_, err := drain(t, e, src)
			require.NoError(t, err)
			assert.Equal(t, tc.want, e.Truncation())
		})
	}
}

// Truncation is carried in the resume cursor: a skip in an early slice still
// marks the run truncated when a later slice reaches the end.
func TestCompleteness_TruncationSurvivesResume(t *testing.T) {
	st := PageState{page: 3, truncated: TruncatedDetailFetch}
	raw, err := MarshalState(st)
	require.NoError(t, err)
	back, err := UnmarshalState(raw)
	require.NoError(t, err)

	var calls atomic.Int32
	srv := pagedAPI(t, 3, &calls)
	src := jobSource()
	src.BaseURL = srv.URL
	e := NewExecutor(apiRecipe(Pagination{Mode: "page_param", Param: "page"}), httptestFetcher{client: srv.Client()})
	for {
		_, _, _, next, done, perr := e.Page(context.Background(), src, back)
		require.NoError(t, perr)
		if done {
			break
		}
		back = next
	}
	assert.Equal(t, TruncatedDetailFetch, e.Truncation())
}
