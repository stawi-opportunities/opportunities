package sitemapcrawler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
)

// serveOddDetail serves a one-leaf board of three postings whose second
// detail page answers with status (and, for a 200, the given body).
func serveOddDetail(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/s.xml\n", srv.URL)
		case "/s.xml":
			_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><urlset><url><loc>%[1]s/job/0</loc></url><url><loc>%[1]s/job/1</loc></url><url><loc>%[1]s/job/2</loc></url></urlset>`, srv.URL)
		case "/job/1":
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, body)
		case "/job/0", "/job/2":
			_, _ = fmt.Fprintf(w, `<script type="application/ld+json">{"@type":"JobPosting","title":"%s","description":"A long enough description for the role.","hiringOrganization":{"name":"Acme"}}</script>`, r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Only a 404/410 proves a posting is gone. Any other unproductive detail
// page (blocked, rate limited, failing, or a 200 with no JobPosting) leaves
// the pass truncated, so reconcile never closes listings it did not see.
func TestDetailOutcomeDecidesCompleteness(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		complete bool
	}{
		{"not found is a takedown", http.StatusNotFound, "", true},
		{"gone is a takedown", http.StatusGone, "", true},
		{"forbidden", http.StatusForbidden, "", false},
		{"unauthorized", http.StatusUnauthorized, "", false},
		{"rate limited", http.StatusTooManyRequests, "", false},
		{"server error", http.StatusInternalServerError, "", false},
		{"bad gateway", http.StatusBadGateway, "", false},
		{"200 without JSON-LD", http.StatusOK, "<html><body>Please enable JavaScript</body></html>", false},
		{"200 with an untitled JobPosting", http.StatusOK, `<script type="application/ld+json">{"@type":"JobPosting"}</script>`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := serveOddDetail(t, tc.status, tc.body)
			c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0").RespectRobots())
			ctx := context.Background()
			it := c.Crawl(ctx, plain(srv.URL)).(*iterator)
			var n int
			for it.Next(ctx) {
				n += len(it.Items())
			}
			require.NoError(t, it.Err())
			assert.Equal(t, 2, n, "the two good postings are kept either way")

			complete, reason := it.Completeness()
			assert.Equal(t, tc.complete, complete)
			if !tc.complete {
				assert.Equal(t, TruncatedDetailFetch, reason)
			}
		})
	}
}
