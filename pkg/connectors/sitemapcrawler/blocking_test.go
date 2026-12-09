package sitemapcrawler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// site serves robots.txt, one or more urlsets and JSON-LD job pages.
type site struct {
	robotsStatus int
	robotsBody   string
	sitemaps     int // number of sub-sitemaps in the index
	perSitemap   int
	lastmod      string
	sitemapFail  bool
	// optOut lists paths on the crawl opt-out list (URL prefixes).
	optOut []string
}

func (s site) serve(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := srv.URL
		switch {
		case r.URL.Path == "/robots.txt":
			if s.robotsStatus != 0 && s.robotsStatus != 200 {
				w.WriteHeader(s.robotsStatus)
				return
			}
			_, _ = fmt.Fprintf(w, "%s\nSitemap: %s/index.xml\n", s.robotsBody, base)
		case r.URL.Path == "/index.xml":
			if s.sitemapFail {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><sitemapindex>`)
			for i := range max(s.sitemaps, 1) {
				_, _ = fmt.Fprintf(w, `<sitemap><loc>%s/s%d.xml</loc></sitemap>`, base, i)
			}
			_, _ = fmt.Fprint(w, `</sitemapindex>`)
		case strings.HasPrefix(r.URL.Path, "/s"):
			var n int
			_, _ = fmt.Sscanf(r.URL.Path, "/s%d.xml", &n)
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><urlset>`)
			for i := range max(s.perSitemap, 1) {
				_, _ = fmt.Fprintf(w, `<url><loc>%s/job/s%d-%d</loc><lastmod>%s</lastmod></url>`, base, n, i, s.lastmod)
			}
			_, _ = fmt.Fprint(w, `</urlset>`)
		case strings.HasPrefix(r.URL.Path, "/job/"):
			_, _ = fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"%s","description":"A long enough description for the role.","hiringOrganization":{"name":"Acme"}}</script></head></html>`, r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func crawlAll(t *testing.T, s site, src func(string) domain.Source, prep func(*iterator)) ([]string, error) {
	t.Helper()
	srv := s.serve(t)
	c := New(optOutClient(srv.URL, s.optOut...))
	it := c.Crawl(context.Background(), src(srv.URL)).(*iterator)
	if prep != nil {
		prep(it)
	}
	var titles []string
	for range 50 {
		if !it.Next(context.Background()) {
			break
		}
		for _, o := range it.Items() {
			titles = append(titles, o.Title)
		}
	}
	return titles, it.Err()
}

func plain(u string) domain.Source { return domain.Source{BaseURL: u} }

// optOutClient is the crawler's client with the given paths of base on the
// opt-out list.
func optOutClient(base string, paths ...string) *httpx.Client {
	rules := make([]crawlpolicy.OptOutRule, 0, len(paths))
	for _, p := range paths {
		rules = append(rules, crawlpolicy.OptOutRule{Kind: crawlpolicy.OptOutURLPrefix, Value: base + p})
	}
	return httpx.NewClient(5*time.Second, "opportunities-bot/2.0").HonourCrawlDelay().
		WithOptOuts(crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList(rules)))
}

// An unreadable robots.txt does not close the host: the crawl goes on to
// the conventional /sitemap.xml (not served here, so nothing is found).
func TestUnreachableRobotsDoesNotCloseTheHost(t *testing.T) {
	_, err := crawlAll(t, site{robotsStatus: 503, perSitemap: 3}, plain, nil)
	require.NotErrorIs(t, err, crawlpolicy.ErrOptedOut)
	require.NotErrorIs(t, err, crawlpolicy.ErrRateLimited)
}

// robots.txt disallowing every job page does not gate crawling.
func TestRobotsDisallowedJobPagesAreCrawled(t *testing.T) {
	titles, err := crawlAll(t, site{robotsBody: "User-agent: *\nDisallow: /", perSitemap: 3}, plain, nil)
	require.NoError(t, err)
	assert.Len(t, titles, 3)
}

// The opt-out list closing every job page makes the run an opted_out wait.
func TestEveryJobPageOptedOutIsReported(t *testing.T) {
	titles, err := crawlAll(t, site{perSitemap: 3, optOut: []string{"/job"}}, plain, nil)
	require.ErrorIs(t, err, crawlpolicy.ErrOptedOut)
	assert.Empty(t, titles)
}

// A sitemap index that fails, with no URL found, is an error.
func TestDiscoveryWithNoURLsAndAFailureIsAnError(t *testing.T) {
	_, err := crawlAll(t, site{robotsBody: "User-agent: *\nAllow: /", sitemapFail: true}, plain, nil)
	require.Error(t, err)
}

// A date-only lastmod is "some time that day": an entry changed on the day
// of the last crawl (after midnight, before the crawl) is still read.
func TestDateOnlyLastmodComparesWithTheDay(t *testing.T) {
	seen := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)
	src := func(u string) domain.Source { return domain.Source{BaseURL: u, LastSeenAt: &seen} }
	titles, err := crawlAll(t, site{robotsBody: "User-agent: *\nAllow: /", perSitemap: 2, lastmod: "2026-11-20"}, src, nil)
	require.NoError(t, err)
	assert.Len(t, titles, 2, "same-day lastmod is kept")

	titles, err = crawlAll(t, site{robotsBody: "User-agent: *\nAllow: /", perSitemap: 2, lastmod: "2026-11-19"}, src, nil)
	require.NoError(t, err)
	assert.Empty(t, titles, "an earlier day is unchanged")
}

// Each Next reads at most one leaf sitemap, so a slice's work is bounded
// and a later slice resumes at the leaf it stopped at: the tail of a large
// index is reached over successive slices.
func TestLargeIndexIsReadLeafByLeafAcrossSlices(t *testing.T) {
	srv := site{robotsBody: "User-agent: *\nAllow: /", sitemaps: 5, perSitemap: 2}.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0").HonourCrawlDelay())
	ctx := context.Background()

	first := c.Crawl(ctx, plain(srv.URL))
	require.True(t, first.Next(ctx))
	assert.Len(t, first.Items(), 2, "one leaf's batch")
	require.True(t, first.Next(ctx))
	cp := first.(*iterator).Checkpoint()
	require.NotNil(t, cp)

	var titles []string
	second := c.CrawlResume(ctx, plain(srv.URL), cp)
	for second.Next(ctx) {
		for _, o := range second.Items() {
			titles = append(titles, o.Title)
		}
	}
	require.NoError(t, second.Err())
	assert.Equal(t, []string{"/job/s2-0", "/job/s2-1", "/job/s3-0", "/job/s3-1", "/job/s4-0", "/job/s4-1"}, titles,
		"the second slice continues at the third leaf")
	complete, reason := second.(*iterator).Completeness()
	assert.True(t, complete, reason)
}

// A pass that skipped unchanged entries (lastmod cutoff) is incremental:
// not complete for takedowns, but it did reach the end.
func TestIncrementalPassIsNotComplete(t *testing.T) {
	seen := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	srv := site{robotsBody: "User-agent: *\nAllow: /", sitemaps: 2, perSitemap: 2, lastmod: "2026-11-01"}.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), domain.Source{BaseURL: srv.URL, LastSeenAt: &seen})
	for it.Next(context.Background()) {
	}
	require.NoError(t, it.Err())
	complete, reason := it.(*iterator).Completeness()
	assert.False(t, complete)
	assert.Equal(t, connectors.Incremental, reason)
}

// A job page that could not be fetched (here: on the opt-out list) makes
// the pass truncated.
func TestDetailFetchFailureTruncatesThePass(t *testing.T) {
	titles, err := crawlAll(t, site{perSitemap: 2, optOut: []string{"/job/s0-1"}}, plain, nil)
	require.NoError(t, err)
	assert.Len(t, titles, 1)
}
