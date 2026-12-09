package httpx

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

const botUA = "opportunities-bot/2.0 (+https://stawicv.com)"

// Every request identifies as the crawler: its own User-Agent and the
// caller's headers, none of a browser's (no Sec-CH-UA, Sec-Fetch-*,
// Accept-Language, Upgrade-Insecure-Requests). There is no emulation mode.
func TestEveryRequestSendsOnlyTheBotIdentity(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	c := NewClient(5*time.Second, botUA)

	for _, hdr := range []map[string]string{nil, {"Accept": "application/json"}} {
		_, _, err := c.Get(context.Background(), srv.URL, hdr)
		require.NoError(t, err)
		assert.Equal(t, botUA, got.Get("User-Agent"))
		for _, h := range []string{"Sec-Ch-Ua", "Sec-Fetch-Mode", "Sec-Fetch-Site", "Accept-Language", "Upgrade-Insecure-Requests"} {
			assert.Emptyf(t, got.Get(h), "request must not send %s", h)
		}
	}
	assert.Equal(t, "application/json", got.Get("Accept"))
}

// A body over the cap is an error, not silently cut.
func TestOversizedBodyIsAnError(t *testing.T) {
	big := make([]byte, maxBodyBytes+10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(big)
	}))
	defer srv.Close()
	_, _, err := NewClient(30*time.Second, botUA).Get(context.Background(), srv.URL, nil)
	require.ErrorIs(t, err, ErrBodyTooLarge)
}

// gzip is negotiated and undone by the transport.
func TestGzipBodiesAreDecoded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			_, _ = w.Write([]byte("plain"))
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		_, _ = zw.Write([]byte("decoded"))
		_ = zw.Close()
	}))
	defer srv.Close()
	body, _, err := NewClient(5*time.Second, botUA).Get(context.Background(), srv.URL, nil)
	require.NoError(t, err)
	assert.Equal(t, "decoded", string(body))
}

type robotsServer struct {
	mu       sync.Mutex
	robots   string
	hits     map[string]int
	lastUA   string
	lastBody string
}

func (s *robotsServer) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hits == nil {
		s.hits = map[string]int{}
	}
	s.hits[r.URL.Path]++
	if r.URL.Path == "/robots.txt" {
		s.lastUA = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(s.robots))
		return
	}
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		s.lastBody = string(b)
	}
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// robots.txt does not gate crawling (owner's decision, 2026-12-09): a URL
// it disallows is fetched, for GET, POST and the reachability probe alike.
// robots.txt is still read, once per host, with the bot's own identity, for
// its Crawl-delay.
func TestRobotsDisallowDoesNotBlock(t *testing.T) {
	rs := &robotsServer{robots: "User-agent: *\nDisallow: /\n\nUser-agent: opportunities-bot\nDisallow: /private\n"}
	srv := httptest.NewServer(http.HandlerFunc(rs.handler))
	defer srv.Close()
	c := NewClient(5*time.Second, botUA).HonourCrawlDelay()
	ctx := context.Background()

	body, status, err := c.Get(ctx, srv.URL+"/private/x", nil)
	require.NoError(t, err, "a disallowed URL is fetched")
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"ok":true}`, string(body))

	status, err = c.Verify(ctx, srv.URL+"/private/y")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)

	_, status, err = c.Post(ctx, srv.URL+"/private/search", []byte(`{"limit":20}`), map[string]string{"Content-Type": "application/json"})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)

	rs.mu.Lock()
	defer rs.mu.Unlock()
	assert.Equal(t, 1, rs.hits["/robots.txt"], "robots.txt is cached per host")
	assert.Equal(t, 1, rs.hits["/private/x"])
	assert.Equal(t, botUA, rs.lastUA, "robots.txt is read with the bot's identity")
	assert.JSONEq(t, `{"limit":20}`, rs.lastBody)
}

// A host whose robots.txt answers 5xx is crawled all the same (no hints).
func TestUnreachableRobotsDoesNotBlock(t *testing.T) {
	var jobHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		jobHits++
	}))
	defer srv.Close()
	c := NewClient(5*time.Second, botUA).HonourCrawlDelay()
	_, _, err := c.Get(context.Background(), srv.URL+"/jobs", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, jobHits)
}

type countingDoer struct{ calls int }

func (d *countingDoer) Do(*http.Request) (*http.Response, error) {
	d.calls++
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok"))}, nil
}

// A site on the opt-out list is refused by the client, for every method and
// the reachability probe, before any request (robots.txt included) is sent;
// sites whose terms once excluded them are fetched like any other.
func TestOptedOutSitesAreNeverFetched(t *testing.T) {
	d := &countingDoer{}
	optOuts := crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
		{Kind: crawlpolicy.OptOutBrand, Value: "jobberman"},
		{Kind: crawlpolicy.OptOutURLPrefix, Value: "boards.greenhouse.io/acme"},
	}))
	c := NewClientFromDoer(d, botUA).HonourCrawlDelay().WithOptOuts(optOuts)
	ctx := context.Background()
	for _, u := range []string{
		"https://www.jobberman.com/jobs", "https://www.jobberman.com.gh/listings/x",
		"https://boards.greenhouse.io/acme/jobs/1",
	} {
		_, _, err := c.Get(ctx, u, nil)
		require.ErrorIs(t, err, crawlpolicy.ErrOptedOut, u)
		_, _, err = c.Post(ctx, u, []byte("{}"), nil)
		require.ErrorIs(t, err, crawlpolicy.ErrOptedOut, u)
		_, err = c.Verify(ctx, u)
		require.ErrorIs(t, err, crawlpolicy.ErrOptedOut, u)
		require.ErrorIs(t, c.CheckPolicy(ctx, u), crawlpolicy.ErrOptedOut, u)
	}
	assert.Zero(t, d.calls, "nothing was requested, robots.txt included")

	for _, u := range []string{"https://www.brightermonday.co.ke/jobs", "https://www.linkedin.com/jobs", "https://boards.greenhouse.io/other"} {
		_, _, err := c.Get(ctx, u, nil)
		require.NoError(t, err, "%s: terms no longer gate crawling", u)
	}
}

// A redirect cannot carry the crawler onto an opted-out site: the public
// client's redirect policy refuses the hop, and whatever the doer, an
// answer from an opted-out site is not used.
func TestOptOutRefusesRedirects(t *testing.T) {
	optOuts := crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
		{Kind: crawlpolicy.OptOutDomain, Value: "optedout.example"},
	}))
	mk := func(ctx context.Context, u string) *http.Request {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		require.NoError(t, err)
		return r
	}
	ctx := withOptOuts(context.Background(), optOuts)
	err := publicRedirectPolicy(mk(ctx, "https://jobs.optedout.example/1"), []*http.Request{mk(ctx, "https://example.org/a")})
	require.ErrorIs(t, err, crawlpolicy.ErrOptedOut)
	require.NoError(t, publicRedirectPolicy(mk(ctx, "https://example.net/1"), []*http.Request{mk(ctx, "https://example.org/a")}))

	d := redirectedDoer{to: "https://optedout.example/jobs"}
	_, _, err = NewClientFromDoer(d, botUA).WithOptOuts(optOuts).Get(context.Background(), "https://example.org/a", nil)
	require.ErrorIs(t, err, crawlpolicy.ErrOptedOut)
}

// A caller cannot change the crawler's identity: User-Agent and Sec-*
// headers it passes are dropped.
func TestCallerCannotOverrideIdentity(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
	}))
	defer srv.Close()
	_, _, err := NewClient(5*time.Second, botUA).Get(context.Background(), srv.URL, map[string]string{
		"User-Agent": "Mozilla/5.0 Chrome/131", "user-agent": "x", "Sec-Ch-Ua": `"Chrome"`, "Sec-Fetch-Mode": "navigate",
		"X-Api-Key": "k",
	})
	require.NoError(t, err)
	assert.Equal(t, botUA, got.Get("User-Agent"))
	assert.Empty(t, got.Get("Sec-Ch-Ua"))
	assert.Empty(t, got.Get("Sec-Fetch-Mode"))
	assert.Equal(t, "k", got.Get("X-Api-Key"), "other headers pass through")
}
