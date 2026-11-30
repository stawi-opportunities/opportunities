package sitemapcrawler

import (
	"context"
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
