package sitemapcrawler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

// A host rate-limiting the crawler (HTTP 429 on robots.txt or on a leaf
// sitemap) ends the slice as rate-limited for a back-off; the leaf is not
// counted as failed or skipped, and the pass is not truncated by it.
func TestRateLimitedHostBacksOff(t *testing.T) {
	cases := map[string]func(w http.ResponseWriter, r *http.Request, base string) bool{
		"robots.txt": func(w http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path == "/robots.txt" {
				w.WriteHeader(http.StatusTooManyRequests)
				return true
			}
			return false
		},
		"leaf sitemap": func(w http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path == "/s.xml" {
				w.WriteHeader(http.StatusTooManyRequests)
				return true
			}
			return false
		},
	}
	for name, limited := range cases {
		t.Run(name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if limited(w, r, srv.URL) {
					return
				}
				switch r.URL.Path {
				case "/robots.txt":
					_, _ = fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/index.xml\n", srv.URL)
				case "/index.xml":
					_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%s/s.xml</loc></sitemap></sitemapindex>`, srv.URL)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0").HonourCrawlDelay())
			it := c.Crawl(context.Background(), plain(srv.URL)).(*iterator)
			for it.Next(context.Background()) {
			}
			require.ErrorIs(t, it.Err(), crawlpolicy.ErrRateLimited)
			require.False(t, it.leafFailed, "not a failed leaf")
			require.Empty(t, it.trunc, "the pass is not truncated by a back-off")
		})
	}
}
