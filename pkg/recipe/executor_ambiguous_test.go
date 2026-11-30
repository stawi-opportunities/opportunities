package recipe

import (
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

// A sitemap job page that answers 200 but yields no usable listing (a
// challenge page) leaves the pass truncated: the posting may be live, and a
// complete pass would reconcile it away. The stock MyJobMag recipes take
// this path.
func TestCompleteness_SitemapChallengeDetailIsTruncated(t *testing.T) {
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
	all, err := drain(t, e, domain.Source{BaseURL: base, Kinds: []string{"job"}})
	require.NoError(t, err)
	assert.Len(t, all, 4, "the challenge page yields nothing")
	assert.Equal(t, TruncatedDetailUnusable, e.Truncation())
}

// The same on an HTML listing: a detail page answering 200 with nothing
// usable truncates the pass, and the other listings are kept.
func TestCompleteness_HTMLChallengeDetailIsTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listing([]string{"/d/1", "/d/wall"}, ""))
	})
	mux.HandleFunc("/d/1", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
	mux.HandleFunc("/d/wall", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, challengePage) })
	e, err := runHTML(t, mux, Pagination{Mode: "next_link", Next: nextLink})
	require.NoError(t, err)
	assert.Equal(t, TruncatedDetailUnusable, e.Truncation())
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
