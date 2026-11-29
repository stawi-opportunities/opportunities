package sitemapcrawler

import (
	"bytes"
	"compress/gzip"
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
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// board serves robots.txt → a sitemap index → a gzipped urlset of job pages,
// each carrying schema.org JobPosting JSON-LD.
type board struct {
	mu      sync.Mutex
	jobs    []string // job slugs, in sitemap order
	lastmod string
	fetched map[string]int
}

func (b *board) handler(srv **httptest.Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		base := (*srv).URL
		b.fetched[r.URL.Path]++
		switch {
		case r.URL.Path == "/robots.txt":
			_, _ = fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/sitemap-index.xml\n", base)
		case r.URL.Path == "/sitemap-index.xml":
			_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><sitemapindex><sitemap><loc>%s/sitemap-jobs.xml.gz</loc></sitemap></sitemapindex>`, base)
		case r.URL.Path == "/sitemap-jobs.xml.gz":
			var x strings.Builder
			x.WriteString(`<?xml version="1.0"?><urlset>`)
			for _, j := range b.jobs {
				fmt.Fprintf(&x, `<url><loc>%s/job/%s</loc><lastmod>%s</lastmod></url>`, base, j, b.lastmod)
			}
			x.WriteString(`</urlset>`)
			var gz bytes.Buffer
			zw := gzip.NewWriter(&gz)
			_, _ = zw.Write([]byte(x.String()))
			_ = zw.Close()
			_, _ = w.Write(gz.Bytes())
		case strings.HasPrefix(r.URL.Path, "/job/"):
			slug := strings.TrimPrefix(r.URL.Path, "/job/")
			_, _ = fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting",
"title":"Role %s","description":"A long enough description of role %s for the tests.","hiringOrganization":{"@type":"Organization","name":"Acme"},
"jobLocation":{"@type":"Place","address":{"addressCountry":"KE","addressLocality":"Nairobi"}}}</script></head><body></body></html>`, slug, slug)
		default:
			http.NotFound(w, r)
		}
	}
}

func newBoard(t *testing.T, n int) (*board, *httptest.Server) {
	t.Helper()
	b := &board{lastmod: "2026-11-01", fetched: map[string]int{}}
	for i := range n {
		b.jobs = append(b.jobs, fmt.Sprintf("j%03d", i))
	}
	var srv *httptest.Server
	srv = httptest.NewServer(b.handler(&srv))
	t.Cleanup(srv.Close)
	return b, srv
}

// drain runs at most pages Next calls and returns the titles seen.
func drain(ctx context.Context, it connectors.CrawlIterator, pages int) []string {
	var titles []string
	for range pages {
		if !it.Next(ctx) {
			break
		}
		for _, o := range it.Items() {
			titles = append(titles, o.Title)
		}
	}
	return titles
}

func TestSitemapCrawlReadsEveryJobOfAGzippedSitemap(t *testing.T) {
	_, srv := newBoard(t, 45)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), domain.Source{BaseURL: srv.URL})
	titles := drain(context.Background(), it, 10)
	require.NoError(t, it.Err())
	assert.Len(t, titles, 45)
	assert.True(t, connectors.Exhausted(it))
}

// A run cut after one slice continues where it stopped: the next slice
// does not re-read the first batch, even when new jobs were published at
// the top of the sitemap in between.
func TestSitemapCrawlResumesAcrossSlices(t *testing.T) {
	b, srv := newBoard(t, 45)
	ctx := context.Background()
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	src := domain.Source{BaseURL: srv.URL}

	first := c.Crawl(ctx, src)
	got := drain(ctx, first, 1)
	require.Len(t, got, batchSize)
	assert.False(t, connectors.Exhausted(first))
	cur := first.Cursor()
	require.NotNil(t, cur)
	var saved cursor
	require.NoError(t, json.Unmarshal(cur, &saved))
	assert.Equal(t, batchSize, saved.Pos)
	assert.Equal(t, srv.URL+"/job/j019", saved.Last)

	b.mu.Lock()
	b.jobs = append([]string{"new1", "new2"}, b.jobs...)
	b.mu.Unlock()

	second := c.CrawlResume(ctx, src, &connectors.CheckpointState{Cursor: cur})
	rest := drain(ctx, second, 10)
	require.NoError(t, second.Err())
	require.Len(t, rest, 25, "the 25 jobs after the last one finished")
	assert.Equal(t, "Role j020", rest[0])
	assert.True(t, connectors.Exhausted(second))

	b.mu.Lock()
	defer b.mu.Unlock()
	assert.Equal(t, 1, b.fetched["/job/j000"], "the first batch is not fetched again")
}

// When the last finished URL left the sitemap, the saved position is used.
func TestSitemapCrawlResumeFallsBackToPosition(t *testing.T) {
	_, srv := newBoard(t, 30)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	cur, _ := json.Marshal(cursor{Pos: 25, Last: "https://gone.example/job/x"})
	it := c.CrawlResume(context.Background(), domain.Source{BaseURL: srv.URL}, &connectors.CheckpointState{Cursor: cur})
	assert.Len(t, drain(context.Background(), it, 5), 5)
}

// The incremental lastmod filter applies to a fresh run only: a resumed run
// must finish the URLs its first slice kept.
func TestSitemapCrawlResumeIgnoresLastSeen(t *testing.T) {
	_, srv := newBoard(t, 30)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	seen := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC) // after every lastmod
	src := domain.Source{BaseURL: srv.URL, LastSeenAt: &seen}

	fresh := c.Crawl(context.Background(), src)
	assert.Empty(t, drain(context.Background(), fresh, 5), "unchanged entries are skipped on a fresh run")

	cur, _ := json.Marshal(cursor{Pos: 20, Last: srv.URL + "/job/j019"})
	resumed := c.CrawlResume(context.Background(), src, &connectors.CheckpointState{Cursor: cur})
	assert.Len(t, drain(context.Background(), resumed, 5), 10)
}

func TestSitemapCrawlBadCursorStartsOver(t *testing.T) {
	_, srv := newBoard(t, 5)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	it := c.CrawlResume(context.Background(), domain.Source{BaseURL: srv.URL}, &connectors.CheckpointState{Cursor: json.RawMessage(`"x"`)})
	assert.Len(t, drain(context.Background(), it, 5), 5)
}
