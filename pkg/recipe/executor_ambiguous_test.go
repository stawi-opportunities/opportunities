package recipe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// challengePage is what a bot wall or interstitial answers with: 200, no
// JobPosting, nothing the recipe can build a listing from.
const challengePage = `<html><head><title></title></head><body>Just a moment...</body></html>`

// drainUnusable runs the crawl to its end and collects the items and the
// unusable detail pages each page reported.
func drainUnusable(t *testing.T, e *Executor, src domain.Source) ([]domain.ExternalOpportunity, []string) {
	t.Helper()
	var all []domain.ExternalOpportunity
	var unusable []string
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
	assert.Equal(t, []string{base + "/job/3"}, unusable)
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
	assert.Equal(t, []string{srv.URL + "/d/wall"}, unusable)
	assert.Empty(t, e.Truncation())
}

// A link_pattern recipe also picks up category and pagination pages under
// the pattern. Those give no listing on every pass; they are skipped, not
// reported. A detail-shaped URL is reported; detail_pattern, when set,
// decides instead of the default shape.
func TestUnusable_NonDetailPagesAreSkipped(t *testing.T) {
	cases := []struct {
		name          string
		detailPattern string
		reported      []string
	}{
		{name: "default shape", reported: []string{"/jobs/wall-role"}},
		{name: "detail_pattern", detailPattern: `/jobs/[a-z]+-\d+$`, reported: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/board", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `<html><body>
					<a href="/jobs/dev-1">a</a> <a href="/jobs/wall-role">b</a>
					<a href="/jobs/">all jobs</a> <a href="/jobs/?page=2">page 2</a></body></html>`)
			})
			mux.HandleFunc("/jobs/", func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/jobs/dev-1" {
					_, _ = fmt.Fprint(w, ldDetail)
					return
				}
				_, _ = fmt.Fprint(w, challengePage) // the wall, the index, page 2
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			r := htmlRecipe(Pagination{Mode: "next_link", Next: nextLink})
			r.List = ListRule{Mode: "selector", LinkPattern: "/jobs/", DetailPattern: tc.detailPattern,
				Pagination: Pagination{Mode: "next_link", Next: nextLink}}
			require.NoError(t, r.Validate())
			src := jobSource()
			src.BaseURL = srv.URL + "/board"
			e := NewExecutor(r, httptestFetcher{client: srv.Client()})
			all, unusable := drainUnusable(t, e, src)
			assert.Len(t, all, 1)
			var want []string
			for _, p := range tc.reported {
				want = append(want, srv.URL+p)
			}
			assert.Equal(t, want, unusable)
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
