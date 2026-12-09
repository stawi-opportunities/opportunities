package destination

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

func stopOf(t *testing.T, err error) *StopError {
	t.Helper()
	var se *StopError
	require.True(t, errors.As(err, &se), "want a StopError, got %v", err)
	return se
}

func TestFetch_FollowsRedirectsHopByHopWithHonestIdentity(t *testing.T) {
	d := newRoutedDoer()
	d.handle("board.example", site{"/jobs/1/apply": redirect(http.StatusFound, "https://bit.ly/abc")})
	d.handle("bit.ly", site{"/abc": redirect(http.StatusMovedPermanently, "https://careers.acme.example/jobs/1")})
	d.handle("careers.acme.example", site{"/jobs/1": func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, testUA, r.Header.Get("User-Agent"))
		require.Empty(t, r.Header.Get("Sec-Ch-Ua"), "no browser emulation")
		page("<html><body>ok</body></html>")(w, r)
	}})

	p, err := testFetcher(d).Fetch(context.Background(), "https://board.example/jobs/1/apply", "")

	require.NoError(t, err)
	require.Equal(t, "https://careers.acme.example/jobs/1", p.URL)
	require.Equal(t, http.StatusOK, p.Status)
	require.Equal(t, []string{"https://board.example/jobs/1/apply", "https://bit.ly/abc", "https://careers.acme.example/jobs/1"}, p.Hops)
}

func TestFetch_FollowsImmediateMetaRefresh(t *testing.T) {
	d := newRoutedDoer()
	d.handle("go.example", site{"/x": page(`<html><head><meta http-equiv="refresh" content="0; url=https://jobs.acme.example/7"></head></html>`)})
	d.handle("jobs.acme.example", site{"/7": page("<html><body>job</body></html>")})

	p, err := testFetcher(d).Fetch(context.Background(), "https://go.example/x", "")

	require.NoError(t, err)
	require.Equal(t, "https://jobs.acme.example/7", p.URL)
}

func TestFetch_StopsAtTraps(t *testing.T) {
	cases := []struct {
		name   string
		start  string
		routes map[string]site
		kind   string
		reason string
	}{
		{name: "redirect loop", start: "https://a.example/1",
			routes: map[string]site{"a.example": {"/1": redirect(302, "https://b.example/2")}, "b.example": {"/2": redirect(302, "https://a.example/1")}},
			kind:   StopTrap, reason: TrapRedirectLoop},
		{name: "too many redirects", start: "https://a.example/0",
			routes: map[string]site{"a.example": {
				"/0": redirect(302, "/1"), "/1": redirect(302, "/2"), "/2": redirect(302, "/3"),
				"/3": redirect(302, "/4"), "/4": redirect(302, "/5"), "/5": redirect(302, "/6"), "/6": page("x"),
			}},
			kind: StopTrap, reason: TrapTooManyRedirects},
		{name: "shortener chain", start: "https://bit.ly/1",
			routes: map[string]site{
				"bit.ly": {"/1": redirect(302, "https://tinyurl.com/2")}, "tinyurl.com": {"/2": redirect(302, "https://t.co/3")},
				"t.co": {"/3": redirect(302, "https://acme.example/job")},
			},
			kind: StopTrap, reason: TrapShortenerChain},
		{name: "infinite parameter space", start: "https://a.example/cal/2026/cal/2026/cal/2026/cal/2026",
			routes: map[string]site{}, kind: StopTrap, reason: TrapParameterSpace},
		{name: "non-http scheme", start: "https://a.example/x",
			routes: map[string]site{"a.example": {"/x": redirect(302, "file:///etc/passwd")}}, kind: StopTrap, reason: TrapBadURL},
		{name: "site on the opt-out list", start: "https://jobs.optedout.example/1",
			routes: map[string]site{"jobs.optedout.example": {"/1": page("job")}}, kind: StopOptedOut, reason: "opted_out"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newRoutedDoer()
			for h, s := range tc.routes {
				d.handle(h, s)
			}
			_, err := testFetcher(d).Fetch(context.Background(), tc.start, "")
			se := stopOf(t, err)
			require.Equal(t, tc.kind, se.Kind)
			require.Equal(t, tc.reason, se.Reason)
		})
	}
}

func TestFetch_RobotsSpecificGroupAllowsOurAgent(t *testing.T) {
	d := newRoutedDoer()
	d.handle("ok.example", site{
		"/robots.txt": page("User-agent: *\nDisallow: /\n\nUser-agent: opportunities-bot\nAllow: /\n"),
		"/jobs/1":     page("<html><body>job</body></html>"),
	})
	p, err := testFetcher(d).Fetch(context.Background(), "https://ok.example/jobs/1", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, p.Status)
}

func TestFetch_RobotsIsFetchedOncePerHost(t *testing.T) {
	d := newRoutedDoer()
	d.handle("c.example", site{"/robots.txt": page("User-agent: *\nAllow: /\n"), "/1": page("a"), "/2": page("b")})
	f := testFetcher(d)
	for _, p := range []string{"/1", "/2"} {
		_, err := f.Fetch(context.Background(), "https://c.example"+p, "")
		require.NoError(t, err)
	}
	n := 0
	for _, p := range d.paths() {
		if p == "c.example/robots.txt" {
			n++
		}
	}
	require.Equal(t, 1, n)
}

// A destination (or a redirect from one) that points at a private,
// loopback or metadata address is refused at dial time by the public-only
// client, whatever name the URL uses.
func TestFetch_RefusesPrivateDestinations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("internal")) }))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	for _, target := range []string{
		srv.URL + "/admin",                        // loopback literal
		"http://localhost:" + port + "/admin",     // a name resolving to loopback (rebinding)
		"http://169.254.169.254/latest/meta-data", // cloud metadata
		"http://[::1]:" + port + "/",
		"http://10.1.2.3/",
	} {
		t.Run(target, func(t *testing.T) {
			d := newRoutedDoer()
			d.handle("jobs.acme.example", site{"/1": redirect(http.StatusFound, target)})
			_, ferr := testFetcher(d).Fetch(context.Background(), "https://jobs.acme.example/1", "")
			se := stopOf(t, ferr)
			require.Equal(t, StopTrap, se.Kind)
			require.Equal(t, TrapNonPublic, se.Reason)
			require.ErrorIs(t, ferr, httpx.ErrNonPublicAddress)
		})
	}
}

func TestFetch_HonoursCancellation(t *testing.T) {
	d := newRoutedDoer()
	d.handle("a.example", site{"/1": page("x")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := testFetcher(d).Fetch(ctx, "https://a.example/1", "")
	require.ErrorIs(t, err, context.Canceled)
}

// A site on the opt-out list: the hop is refused before any request reaches
// it, robots.txt included, even when a board redirects there. A board whose
// terms once excluded it (Jobberman) is fetched like any other.
func TestFetch_RefusesOptedOutHostsBeforeRequesting(t *testing.T) {
	d := newRoutedDoer()
	d.handle("go.example", site{"/r": redirect(http.StatusFound, "https://www.optedout.example/listings/42")})
	d.handle("www.optedout.example", site{"/listings/42": page("job")})
	_, err := testFetcher(d).Fetch(context.Background(), "https://go.example/r", "")
	var se *StopError
	require.ErrorAs(t, err, &se)
	require.Equal(t, StopOptedOut, se.Kind)
	require.ErrorIs(t, err, crawlpolicy.ErrOptedOut)
	for _, p := range d.paths() {
		require.NotContains(t, p, "optedout", "nothing is requested from an opted-out host")
	}

	d.handle("www.jobberman.com", site{"/listings/42": page("job")})
	p, err := testFetcher(d).Fetch(context.Background(), "https://www.jobberman.com/listings/42", "")
	require.NoError(t, err, "terms no longer gate crawling")
	require.Equal(t, http.StatusOK, p.Status)
}

// robots.txt does not gate the fetch: a page it disallows, or on a host
// whose robots.txt does not answer, is fetched.
func TestFetch_RobotsDoNotStopThePage(t *testing.T) {
	d := newRoutedDoer()
	d.handle("no.example", site{"/robots.txt": page("User-agent: *\nDisallow: /\n"), "/jobs/1": page("job")})
	d.handle("down.example", site{"/robots.txt": status(503, "down"), "/jobs/1": page("job")})
	for _, u := range []string{"https://no.example/jobs/1", "https://down.example/jobs/1"} {
		p, err := testFetcher(d).Fetch(context.Background(), u, "")
		require.NoError(t, err, u)
		require.Equal(t, http.StatusOK, p.Status, u)
	}
}

// A 429 leaves the host alone for at least its Retry-After: the next fetch
// to it is refused without a request, and other hosts are unaffected.
func TestFetch_BacksOffAfter429(t *testing.T) {
	d := newRoutedDoer()
	d.handle("busy.example", site{"/1": func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	}, "/2": page("b")})
	d.handle("calm.example", site{"/1": page("a")})
	f := testFetcher(d)
	now := time.Now()
	f.now = func() time.Time { return now }

	_, err := f.Fetch(context.Background(), "https://busy.example/1", "")
	var se *StopError
	require.ErrorAs(t, err, &se)
	require.Equal(t, StopRateLimited, se.Kind)
	require.Equal(t, "http_429", se.Reason)
	require.Equal(t, 10*time.Minute, se.RetryAfter, "Retry-After honoured")

	before := len(d.paths())
	_, err = f.Fetch(context.Background(), "https://busy.example/2", "")
	require.ErrorAs(t, err, &se)
	require.Equal(t, StopRateLimited, se.Kind)
	require.Equal(t, "cooldown", se.Reason)
	require.Len(t, d.paths(), before, "nothing is requested while the host cools down")

	_, err = f.Fetch(context.Background(), "https://calm.example/1", "")
	require.NoError(t, err)

	now = now.Add(11 * time.Minute)
	_, err = f.Fetch(context.Background(), "https://busy.example/2", "")
	require.NoError(t, err, "the host is asked again once the cooldown ends")
}

// A robots.txt answering 429 is the host asking us to slow down too.
func TestFetch_RobotsRateLimitedBacksOff(t *testing.T) {
	d := newRoutedDoer()
	d.handle("r.example", site{"/robots.txt": status(http.StatusTooManyRequests, ""), "/1": page("a")})
	_, err := testFetcher(d).Fetch(context.Background(), "https://r.example/1", "")
	var se *StopError
	require.ErrorAs(t, err, &se)
	require.Equal(t, StopRateLimited, se.Kind)
	for _, p := range d.paths() {
		require.Equal(t, "r.example/robots.txt", p, "the page itself is never requested")
	}
}

// Crawl-delay slows the shared per-host limiter, so the crawl and the
// enrichment both space their requests to that host by it.
func TestFetch_CrawlDelaySlowsTheSharedLimiter(t *testing.T) {
	d := newRoutedDoer()
	d.handle("slow.example", site{"/robots.txt": page("User-agent: *\nCrawl-delay: 1\n"), "/1": page("a"), "/2": page("b")})
	limiter := httpx.NewHostLimiter(time.Millisecond)
	var mu sync.Mutex
	var grants []time.Time
	limiter.OnGrant(func(host string, at time.Time) {
		if host == "slow.example" {
			mu.Lock()
			grants = append(grants, at)
			mu.Unlock()
		}
	})
	f := NewFetcher(d, limiter, FetchConfig{UserAgent: testUA, HostInterval: time.Millisecond})
	for _, p := range []string{"/1", "/2"} {
		_, err := f.Fetch(context.Background(), "https://slow.example"+p, "")
		require.NoError(t, err)
	}
	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, len(grants), 2)
	last := grants[len(grants)-1]
	prev := grants[len(grants)-2]
	require.GreaterOrEqual(t, last.Sub(prev), 900*time.Millisecond, "page requests spaced by Crawl-delay")
}

// Every request, robots.txt included, identifies as the crawler.
func TestFetch_EveryRequestSendsTheHonestUserAgent(t *testing.T) {
	d := newRoutedDoer()
	d.handle("ua.example", site{"/robots.txt": page("User-agent: *\nAllow: /\n"), "/1": redirect(http.StatusFound, "/2"), "/2": page("b")})
	_, err := testFetcher(d).Fetch(context.Background(), "https://ua.example/1", "")
	require.NoError(t, err)
	d.mu.Lock()
	defer d.mu.Unlock()
	require.Len(t, d.requests, 3)
	for _, r := range d.requests {
		require.Equal(t, testUA, r.Header.Get("User-Agent"), r.URL.String())
	}
}
