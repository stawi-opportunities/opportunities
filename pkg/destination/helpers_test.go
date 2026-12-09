package destination

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

const testUA = "opportunities-bot/2.0 (+https://stawicv.com)"

// routedDoer serves requests for the hosts in routes from in-process
// handlers and sends every other request through the real public-only,
// no-redirect client, so a hop to a private or loopback address meets the
// production SSRF guard.
type routedDoer struct {
	mu       sync.Mutex
	routes   map[string]http.Handler
	fallback HTTPDoer
	requests []*http.Request
}

func newRoutedDoer() *routedDoer {
	return &routedDoer{routes: map[string]http.Handler{}, fallback: httpx.NewPublicNoRedirectClient(5 * time.Second)}
}

func (d *routedDoer) handle(host string, h http.Handler) { d.routes[host] = h }

func (d *routedDoer) Do(req *http.Request) (*http.Response, error) {
	d.mu.Lock()
	d.requests = append(d.requests, req)
	h, ok := d.routes[req.URL.Host]
	d.mu.Unlock()
	if !ok {
		return d.fallback.Do(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func (d *routedDoer) paths() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.requests))
	for _, r := range d.requests {
		out = append(out, r.URL.Host+r.URL.Path)
	}
	return out
}

// site is a tiny host: exact paths map to responses; robots.txt is 404
// unless set.
type site map[string]func(w http.ResponseWriter, r *http.Request)

func (s site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h, ok := s[r.URL.Path]; ok {
		h(w, r)
		return
	}
	http.NotFound(w, r)
}

func page(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}
}

func jsonBody(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func status(code int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func redirect(code int, to string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", to)
		w.WriteHeader(code)
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return string(b)
}

// testOptOuts is the opt-out list the test fetcher carries: optedout.example
// asked us to stop.
var testOptOuts = crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
	{Kind: crawlpolicy.OptOutDomain, Value: "optedout.example"},
}))

func testFetcher(d HTTPDoer) *Fetcher {
	return NewFetcher(d, httpx.NewHostLimiter(time.Millisecond),
		FetchConfig{UserAgent: testUA, HostInterval: time.Millisecond, OptOuts: testOptOuts})
}

func longText(words int) string {
	return strings.TrimSpace(strings.Repeat("Build and run reliable payment services for customers across the region. ", words/10+1))
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
