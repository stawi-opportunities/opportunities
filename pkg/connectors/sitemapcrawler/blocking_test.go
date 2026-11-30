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

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// site serves robots.txt, one or more urlsets and JSON-LD job pages.
type site struct {
	robotsStatus int
	robotsBody   string
	sitemaps     int // number of sub-sitemaps in the index
	perSitemap   int
	lastmod      string
	sitemapFail  bool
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
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0").RespectRobots())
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

// An unreadable robots.txt is an error from the crawl (robots_unreachable),
// not an empty, apparently complete pass.
func TestDiscoveryReportsUnreachableRobots(t *testing.T) {
	_, err := crawlAll(t, site{robotsStatus: 503, perSitemap: 3}, plain, nil)
	require.ErrorIs(t, err, robots.ErrUnreachable)
}

// robots.txt closing every job page makes the run a robots_disallowed wait.
func TestEveryJobPageDisallowedIsReported(t *testing.T) {
	titles, err := crawlAll(t, site{robotsBody: "User-agent: *\nDisallow: /job/", perSitemap: 3}, plain, nil)
	require.ErrorIs(t, err, robots.ErrDisallowed)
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

// Discovery of a large index stops at the slice deadline with what it has.
func TestDiscoveryStopsAtTheSliceDeadline(t *testing.T) {
	titles, err := crawlAll(t, site{robotsBody: "User-agent: *\nAllow: /", sitemaps: 5, perSitemap: 2}, plain,
		func(it *iterator) { it.SetDeadline(time.Now().Add(-time.Second)) })
	require.NoError(t, err)
	assert.Len(t, titles, 2, "only the first sub-sitemap was read before the deadline")
}
