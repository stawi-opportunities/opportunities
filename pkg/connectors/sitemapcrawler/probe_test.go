package sitemapcrawler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// probeBoard serves an index of named leaves, each with two job pages; the
// index and robots.txt can change between slices.
type probeBoard struct {
	mu     sync.Mutex
	robots string
	leaves []string
}

func (b *probeBoard) serve(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		switch {
		case r.URL.Path == "/robots.txt":
			_, _ = fmt.Fprintf(w, "%s\nSitemap: %s/index.xml\n", b.robots, srv.URL)
		case r.URL.Path == "/index.xml":
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><sitemapindex>`)
			for _, l := range b.leaves {
				_, _ = fmt.Fprintf(w, `<sitemap><loc>%s/%s.xml</loc></sitemap>`, srv.URL, l)
			}
			_, _ = fmt.Fprint(w, `</sitemapindex>`)
		case strings.HasSuffix(r.URL.Path, ".xml"):
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".xml")
			_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><urlset><url><loc>%s/job/%s-1</loc></url><url><loc>%s/job/%s-2</loc></url></urlset>`,
				srv.URL, name, srv.URL, name)
		case strings.HasPrefix(r.URL.Path, "/job/"):
			_, _ = fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"%s","description":"A long enough description for the role.","hiringOrganization":{"name":"Acme"}}</script></head></html>`, r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func titlesOf(ctx context.Context, it connectors.CrawlIterator, pages int) []string {
	var out []string
	for range pages {
		if !it.Next(ctx) {
			break
		}
		for _, o := range it.Items() {
			out = append(out, o.Title)
		}
	}
	return out
}

// A leaf robots.txt disallows is skipped and truncates the pass; the board
// is not closed and the allowed leaf's jobs are read.
func TestDisallowedLeafIsSkippedNotTheBoard(t *testing.T) {
	b := &probeBoard{robots: "User-agent: *\nDisallow: /leaf-archive", leaves: []string{"leaf-archive", "leaf-b"}}
	srv := b.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0").RespectRobots())
	it := c.Crawl(context.Background(), plain(srv.URL))
	got := titlesOf(context.Background(), it, 10)
	require.NoError(t, it.Err(), "one disallowed leaf does not close the board")
	assert.Equal(t, []string{"/job/leaf-b-1", "/job/leaf-b-2"}, got)
	complete, reason := it.(*iterator).Completeness()
	assert.False(t, complete)
	assert.Equal(t, TruncatedSitemapFetch, reason)
}

// The cursor names its leaf by URL: when an earlier leaf leaves the index
// between slices, the next slice still resumes in the right leaf (by index
// it would skip a leaf and report a complete pass).
func TestResumeFindsTheLeafByURL(t *testing.T) {
	b := &probeBoard{robots: "User-agent: *\nAllow: /", leaves: []string{"a", "b", "c"}}
	srv := b.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	ctx := context.Background()

	first := c.Crawl(ctx, plain(srv.URL))
	require.Equal(t, []string{"/job/a-1", "/job/a-2"}, titlesOf(ctx, first, 1))
	cp := first.(*iterator).Checkpoint()

	// The next slice is in leaf b... after a's batch the cursor is still
	// on a (finished); simulate the run having moved into b.
	second := c.CrawlResume(ctx, plain(srv.URL), cp)
	require.Equal(t, []string{"/job/b-1", "/job/b-2"}, titlesOf(ctx, second, 1))
	cp = second.(*iterator).Checkpoint()

	b.mu.Lock()
	b.leaves = []string{"b", "c"} // a dropped mid-pass
	b.mu.Unlock()
	third := c.CrawlResume(ctx, plain(srv.URL), cp)
	rest := titlesOf(ctx, third, 10)
	require.NoError(t, third.Err())
	assert.Equal(t, []string{"/job/c-1", "/job/c-2"}, rest, "continues after b, nothing skipped")
	complete, _ := third.(*iterator).Completeness()
	assert.True(t, complete)
}

// When the leaf being read leaves the index, the pass is truncated.
func TestResumeWithTheCurrentLeafGoneIsTruncated(t *testing.T) {
	b := &probeBoard{robots: "User-agent: *\nAllow: /", leaves: []string{"a", "b", "c"}}
	srv := b.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	ctx := context.Background()
	it := c.Crawl(ctx, plain(srv.URL))
	it.(*iterator).batchSize = 1
	require.Len(t, titlesOf(ctx, it, 1), 1) // halfway through a
	cp := it.(*iterator).Checkpoint()

	b.mu.Lock()
	b.leaves = []string{"b", "c"}
	b.mu.Unlock()
	next := c.CrawlResume(ctx, plain(srv.URL), cp)
	titlesOf(ctx, next, 10)
	require.NoError(t, next.Err())
	complete, reason := next.(*iterator).Completeness()
	assert.False(t, complete)
	assert.Equal(t, TruncatedSitemapChanged, reason)
}

// The reviewer's case: robots.txt "Disallow: /private/" and two roots,
// /jobs.xml and /private/sitemap.xml. The closed root is skipped (pass
// truncated), the open one is read; the host is not closed.
func TestOneClosedRootAmongSeveralIsSkipped(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/robots.txt":
			_, _ = fmt.Fprintf(w, "User-agent: *\nDisallow: /private/\nSitemap: %s/jobs.xml\nSitemap: %s/private/sitemap.xml\n", srv.URL, srv.URL)
		case r.URL.Path == "/jobs.xml":
			_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/job/open-1</loc></url></urlset>`, srv.URL)
		case strings.HasPrefix(r.URL.Path, "/job/"):
			_, _ = fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"%s","description":"A long enough description for the role.","hiringOrganization":{"name":"Acme"}}</script></head></html>`, r.URL.Path)
		default:
			t.Errorf("unexpected fetch of %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0").RespectRobots())
	it := c.Crawl(context.Background(), plain(srv.URL))
	got := titlesOf(context.Background(), it, 5)
	require.NoError(t, it.Err())
	assert.Equal(t, []string{"/job/open-1"}, got)
	complete, reason := it.(*iterator).Completeness()
	assert.False(t, complete)
	assert.Equal(t, TruncatedSitemapFetch, reason)

	// Every root closed: the host is closed.
	all := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /private/\nSitemap: http://"+r.Host+"/private/a.xml\nSitemap: http://"+r.Host+"/private/b.xml\n")
	}))
	defer all.Close()
	it = c.Crawl(context.Background(), plain(all.URL))
	titlesOf(context.Background(), it, 5)
	require.ErrorIs(t, it.Err(), robots.ErrDisallowed)
}

// A three-level sitemap (index → sub-index (a, b) → z): a run cut after
// a-1 resumes by re-expanding the sub-index named in its cursor and reads
// a-2, b-1, b-2 and z, and the pass is complete.
func TestResumeReexpandsNestedIndexes(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := srv.URL
		switch {
		case r.URL.Path == "/robots.txt":
			_, _ = fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/index.xml\n", u)
		case r.URL.Path == "/index.xml":
			_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%s/sub-index.xml</loc></sitemap><sitemap><loc>%s/z.xml</loc></sitemap></sitemapindex>`, u, u)
		case r.URL.Path == "/sub-index.xml":
			_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%s/a.xml</loc></sitemap><sitemap><loc>%s/b.xml</loc></sitemap></sitemapindex>`, u, u)
		case strings.HasSuffix(r.URL.Path, ".xml"):
			n := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".xml")
			_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/job/%s-1</loc></url><url><loc>%s/job/%s-2</loc></url></urlset>`, u, n, u, n)
		case strings.HasPrefix(r.URL.Path, "/job/"):
			_, _ = fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"%s","description":"A long enough description for the role.","hiringOrganization":{"name":"Acme"}}</script></head></html>`,
				strings.TrimPrefix(r.URL.Path, "/job/"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	ctx := context.Background()

	first := c.Crawl(ctx, plain(srv.URL)).(*iterator)
	first.batchSize = 1
	require.Equal(t, []string{"a-1"}, titlesOf(ctx, first, 1))
	cp := first.Checkpoint()
	require.Contains(t, string(cp.Cursor), "sub-index.xml", "the cursor names the nested index")

	second := c.CrawlResume(ctx, plain(srv.URL), cp).(*iterator)
	second.batchSize = 1
	rest := titlesOf(ctx, second, 20)
	require.NoError(t, second.Err())
	assert.Equal(t, []string{"a-2", "b-1", "b-2", "z-1", "z-2"}, rest)
	complete, reason := second.Completeness()
	assert.True(t, complete, reason)
}

// A resume whose last finished URL has gone from its leaf falls back to the
// saved position and marks the pass truncated.
func TestResumeFallbackToPositionIsTruncated(t *testing.T) {
	b := &probeBoard{robots: "User-agent: *\nAllow: /", leaves: []string{"a"}}
	srv := b.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	cur, _ := json.Marshal(cursor{LeafURL: srv.URL + "/a.xml", Pos: 1, Last: srv.URL + "/job/gone"})
	it := c.CrawlResume(context.Background(), plain(srv.URL), &connectors.CheckpointState{Cursor: cur})
	titlesOf(context.Background(), it, 5)
	require.NoError(t, it.Err())
	complete, reason := it.(*iterator).Completeness()
	assert.False(t, complete)
	assert.Equal(t, TruncatedSitemapChanged, reason)
}
