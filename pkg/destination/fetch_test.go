package destination

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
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
		{name: "robots disallow", start: "https://shy.example/jobs/1",
			routes: map[string]site{"shy.example": {"/robots.txt": page("User-agent: *\nDisallow: /jobs/\n")}}, kind: StopRobots, reason: "disallowed"},
		{name: "robots unreachable means crawl nothing", start: "https://down.example/jobs/1",
			routes: map[string]site{"down.example": {"/robots.txt": status(503, "down")}}, kind: StopUnreachable, reason: "robots_unreachable"},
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
