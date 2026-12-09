package recipe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// challengePage is what a bot wall or interstitial answers with: 200, no
// JobPosting, nothing the recipe can build a listing from.
const challengePage = `<html><head><title></title></head><body>Just a moment...</body></html>`

// drainUnusable runs the crawl to its end and collects the items and the
// unusable detail pages each page reported.
func drainUnusable(t *testing.T, e *Executor, src domain.Source) ([]domain.ExternalOpportunity, []connectors.UnusablePage) {
	t.Helper()
	var all []domain.ExternalOpportunity
	var unusable []connectors.UnusablePage
	st := PageState{}
	for range 50 {
		items, _, _, next, done, err := e.Page(context.Background(), src, st)
		require.NoError(t, err)
		all = append(all, items...)
		unusable = append(unusable, e.UnusablePages()...)
		if done {
			return all, unusable
		}
		st = next
	}
	t.Fatal("crawl did not end")
	return nil, nil
}

// A sitemap job page that answers 200 but yields no usable listing (a
// challenge page) is reported, not a reason to truncate: the crawl records
// it, and the reconcile keeps a held listing it matches. The stock MyJobMag
// recipes take this path.
func TestUnusable_SitemapChallengeDetailIsReported(t *testing.T) {
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		out := "<urlset>"
		for i := 1; i <= 5; i++ {
			out += fmt.Sprintf("<url><loc>%s/job/%d</loc></url>", base, i)
		}
		_, _ = fmt.Fprint(w, out+"</urlset>")
	})
	mux.HandleFunc("/job/", func(w http.ResponseWriter, req *http.Request) {
		if n, _ := strconv.Atoi(req.URL.Path[len("/job/"):]); n == 3 {
			_, _ = fmt.Fprint(w, challengePage)
			return
		}
		_, _ = fmt.Fprint(w, ldDetail)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	base = srv.URL

	e := NewExecutor(sitemapRecipe(0), httptestFetcher{client: srv.Client()})
	all, unusable := drainUnusable(t, e, domain.Source{BaseURL: base, Kinds: []string{"job"}})
	assert.Len(t, all, 4, "the challenge page yields nothing")
	assert.Equal(t, []connectors.UnusablePage{{URL: base + "/job/3"}}, unusable)
	assert.Empty(t, e.Truncation(), "one unreadable page does not truncate the pass")
}

// The same on an HTML listing.
func TestUnusable_HTMLChallengeDetailIsReported(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listing([]string{"/d/1", "/d/wall"}, ""))
	})
	mux.HandleFunc("/d/1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
	mux.HandleFunc("/d/wall", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, challengePage) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	src := jobSource()
	src.BaseURL = srv.URL + "/p1"
	e := NewExecutor(htmlRecipe(Pagination{Mode: "next_link", Next: nextLink}), httptestFetcher{client: srv.Client()})
	all, unusable := drainUnusable(t, e, src)
	assert.Len(t, all, 1)
	assert.Equal(t, []connectors.UnusablePage{{URL: srv.URL + "/d/wall"}}, unusable)
	assert.Empty(t, e.Truncation())
}

// Every unusable 2xx page is reported, whatever its URL shape: detail URLs
// may carry a query (/jobs?id=123) or tracking parameters, so no shape is
// guessed. Only an explicit list.detail_pattern marks the pages it rules
// out (category and pagination pages the link pattern picked up) as
// NotDetail.
func TestUnusable_EveryPageIsReported(t *testing.T) {
	cases := []struct {
		name          string
		detailPattern string
		want          map[string]bool // path -> NotDetail
	}{
		{name: "no detail_pattern: every page, none ruled out", want: map[string]bool{
			"/jobs?id=123": false, "/jobs/wall-role?utm_source=feed&utm_medium=x": false, "/jobs/": false, "/jobs/?page=2": false}},
		{name: "detail_pattern rules out the listing pages", detailPattern: `/jobs(\?id=\d+|/[a-z-]+(\?utm_[^/]*)?)$`, want: map[string]bool{
			"/jobs?id=123": false, "/jobs/wall-role?utm_source=feed&utm_medium=x": false, "/jobs/": true, "/jobs/?page=2": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/board", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `<html><body>
					<a href="/jobs/dev-1">a</a> <a href="/jobs?id=123">b</a>
					<a href="/jobs/wall-role?utm_source=feed&amp;utm_medium=x">c</a>
					<a href="/jobs/">all jobs</a> <a href="/jobs/?page=2">page 2</a></body></html>`)
			})
			serveJobs := func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/jobs/dev-1" {
					_, _ = fmt.Fprint(w, ldDetail)
					return
				}
				_, _ = fmt.Fprint(w, challengePage)
			}
			mux.HandleFunc("/jobs", serveJobs)
			mux.HandleFunc("/jobs/", serveJobs)
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			r := htmlRecipe(Pagination{Mode: "next_link", Next: nextLink})
			r.List = ListRule{Mode: "selector", LinkPattern: "/jobs", DetailPattern: tc.detailPattern,
				Pagination: Pagination{Mode: "next_link", Next: nextLink}}
			require.NoError(t, r.Validate())
			src := jobSource()
			src.BaseURL = srv.URL + "/board"
			e := NewExecutor(r, httptestFetcher{client: srv.Client()})
			all, unusable := drainUnusable(t, e, src)
			assert.Len(t, all, 1)
			got := map[string]bool{}
			for _, u := range unusable {
				got[strings.TrimPrefix(u.URL, srv.URL)] = u.NotDetail
			}
			assert.Equal(t, tc.want, got)
			assert.Empty(t, e.Truncation())
		})
	}
}

func TestDetailPatternIsValidated(t *testing.T) {
	r := htmlRecipe(Pagination{Mode: "next_link", Next: nextLink})
	r.List.DetailPattern = "("
	require.ErrorContains(t, r.Validate(), "list.detail_pattern")
}

// next_link: past page 1, a page with neither job links nor a next link is
// ambiguous (a block page looks the same) and does not end the pass
// complete. An empty first page is an empty board.
func TestCompleteness_HTMLNextLinkEmptyPageEnd(t *testing.T) {
	t.Run("empty page past the first is ambiguous", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, listing([]string{"/d/1"}, "/p2")) })
		mux.HandleFunc("/p2", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, challengePage) })
		mux.HandleFunc("/d/", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
		e, err := runHTML(t, mux, Pagination{Mode: "next_link", Next: nextLink})
		require.NoError(t, err)
		assert.Equal(t, TruncatedAmbiguousEnd, e.Truncation())
	})
	t.Run("empty first page is an empty board", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, listing(nil, "")) })
		e, err := runHTML(t, mux, Pagination{Mode: "next_link", Next: nextLink})
		require.NoError(t, err)
		assert.Empty(t, e.Truncation())
	})
}

// cursor mode: an empty page past the first, or a cursor that does not
// advance, is ambiguous; a page with listings and no next cursor is the
// natural end.
func TestCompleteness_APICursorEnds(t *testing.T) {
	cases := []struct {
		name  string
		pages map[string]string // cursor ("" = first) -> response
		want  string
	}{
		{"last page has no cursor: complete", map[string]string{
			"":   fmt.Sprintf(`{"jobs":[%s],"next":"c2"}`, apiJob(1)),
			"c2": fmt.Sprintf(`{"jobs":[%s]}`, apiJob(2)),
		}, ""},
		{"empty page past the first: ambiguous", map[string]string{
			"":   fmt.Sprintf(`{"jobs":[%s],"next":"c2"}`, apiJob(1)),
			"c2": `{"jobs":[],"next":"c3"}`,
		}, TruncatedAmbiguousEnd},
		{"empty page past the first without cursor: ambiguous", map[string]string{
			"":   fmt.Sprintf(`{"jobs":[%s],"next":"c2"}`, apiJob(1)),
			"c2": `{"jobs":[]}`,
		}, TruncatedAmbiguousEnd},
		{"cursor did not advance: ambiguous", map[string]string{
			"":   fmt.Sprintf(`{"jobs":[%s],"next":"c2"}`, apiJob(1)),
			"c2": fmt.Sprintf(`{"jobs":[%s],"next":"c2"}`, apiJob(2)),
		}, TruncatedAmbiguousEnd},
		{"empty first page: empty board", map[string]string{"": `{"jobs":[]}`}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				body, ok := tc.pages[req.URL.Query().Get("cur")]
				if !ok {
					http.NotFound(w, req)
					return
				}
				_, _ = fmt.Fprint(w, body)
			}))
			t.Cleanup(srv.Close)
			_, e, err := runAPI(t, srv, Pagination{Mode: "cursor", Param: "cur", MaxPages: 10,
				Cursor: FieldExtractor{From: []string{"record"}, JSONPath: "$.next"}})
			require.NoError(t, err)
			assert.Equal(t, tc.want, e.Truncation())
		})
	}
}

// In api mode every record of a response shares the API page URL, which
// identifies no listing: it is not given as the listing's SourceURL (a
// reconcile would otherwise let one refused record shield the whole page).
// A detail page's URL is its listing's own.
func TestSourceURLIsTheListingsOwnPage(t *testing.T) {
	var calls atomic.Int32
	srv := pagedAPI(t, 2, &calls)
	all, _, err := runAPI(t, srv, Pagination{Mode: "page_param", Param: "page"})
	require.NoError(t, err)
	require.Len(t, all, 2)
	for _, o := range all {
		assert.Empty(t, o.SourceURL, "api record")
	}

	html, base := sitemapServer(t, 2, nil)
	e := NewExecutor(sitemapRecipe(0), httptestFetcher{client: html.Client()})
	items, err := drain(t, e, domain.Source{BaseURL: base, Kinds: []string{"job"}})
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, base+"/job/1", items[0].SourceURL)
}

// A window feed (the newest postings only) never ends a pass complete,
// whatever its stored recipe's pagination says: a cursor crawl that would
// end naturally is truncated as feed_window when list.window is set, and a
// recipe on a known window-feed host is a window feed even without it.
func TestCompleteness_WindowFeedIsNeverComplete(t *testing.T) {
	pages := map[string]string{
		"":   fmt.Sprintf(`{"jobs":[%s],"next":"c2"}`, apiJob(1)),
		"c2": fmt.Sprintf(`{"jobs":[%s]}`, apiJob(2)),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = fmt.Fprint(w, pages[req.URL.Query().Get("cur")])
	}))
	t.Cleanup(srv.Close)
	cursor := Pagination{Mode: "cursor", Param: "cur", MaxPages: 10, Cursor: FieldExtractor{From: []string{"record"}, JSONPath: "$.next"}}

	_, e, err := runAPI(t, srv, cursor)
	require.NoError(t, err)
	require.Empty(t, e.Truncation(), "the same crawl of a whole board is complete")

	src := jobSource()
	src.BaseURL = srv.URL
	r := apiRecipe(cursor)
	r.List.Window = true
	e = NewExecutor(r, httptestFetcher{client: srv.Client()})
	all, err := drain(t, e, src)
	require.NoError(t, err)
	assert.Len(t, all, 2)
	assert.Equal(t, TruncatedFeedWindow, e.Truncation())

	for _, tc := range []struct {
		base, endpoint string
		want           bool
	}{
		{"https://remoteok.com", "https://remoteok.com/api", true},
		{"https://www.remoteok.com", "/api", true},
		{"https://jobicy.com", "https://jobicy.com/api/v2/remote-jobs", true},
		{"https://api.reliefweb.int/v2/jobs?filter[value]=KEN", "", true},
		{"https://arbeitnow.com", "https://www.arbeitnow.com/api/job-board-api", false},
		{"https://boards.greenhouse.io", "https://boards-api.greenhouse.io/v1/boards/{tenant}/jobs", false},
	} {
		r := apiRecipe(cursor)
		r.List.Endpoint = tc.endpoint
		assert.Equal(t, tc.want, r.WindowFeed(tc.base), "%s %s", tc.base, tc.endpoint)
	}
}

// Host matching: the host or any subdomain of a window-feed domain (a
// trailing dot ignored), and a base URL stored without a scheme; a look-alike
// domain is not one. IsWindowSource classifies a stored source by its base
// URL and stored recipe JSON.
func TestWindowFeedHostMatching(t *testing.T) {
	for host, want := range map[string]bool{
		"https://remoteok.com":              true,
		"https://remoteok.io/api":           true,
		"https://www.remoteok.com.":         true,
		"remoteok.com":                      true,
		"https://feeds.jobicy.com/x":        true,
		"https://api.reliefweb.int/v2/jobs": true,
		"https://evilremoteok.com":          false,
		"https://remoteok.com.evil.test":    false,
		"https://reliefweb.int":             false,
		"https://boards.greenhouse.io":      false,
	} {
		assert.Equal(t, want, IsWindowSource(host, ""), host)
	}
	assert.True(t, IsWindowSource("https://board.example.org", `{"list":{"mode":"api","window":true}}`))
	assert.True(t, IsWindowSource("https://board.example.org", `{"list":{"mode":"api","endpoint":"https://remoteok.com/api"}}`))
	assert.False(t, IsWindowSource("https://board.example.org", `{"list":{"mode":"api","endpoint":"/api"}}`))
	assert.False(t, IsWindowSource("https://board.example.org", "{}"))
}

// A sitemap recipe whose host answers robots.txt with 429 ends the slice as
// rate-limited (a back-off), not as a failed sitemap truncating the pass.
func TestRateLimitedRobotsBacksOffASitemapRecipe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	client := httpx.NewClient(5*time.Second, "opportunities-bot/2.0").HonourCrawlDelay()
	e := NewExecutor(sitemapRecipe(0), NewHTTPFetcher(client))
	_, _, _, _, _, err := e.Page(context.Background(), domain.Source{BaseURL: srv.URL, Kinds: []string{"job"}}, PageState{})
	require.ErrorIs(t, err, crawlpolicy.ErrRateLimited)
	assert.Empty(t, e.Truncation())
}
