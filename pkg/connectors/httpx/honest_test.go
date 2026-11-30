package httpx

import (
	"compress/gzip"
	"context"
	"errors"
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
	"github.com/stawi-opportunities/opportunities/pkg/robots"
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

// With RespectRobots a disallowed URL is never requested, robots.txt is
// fetched once per host with the bot's own identity, and allowed URLs go
// through, for GET and POST alike.
func TestRespectRobotsGatesEveryRequest(t *testing.T) {
	rs := &robotsServer{robots: "User-agent: *\nDisallow: /private\nDisallow: /*page=*\n"}
	srv := httptest.NewServer(http.HandlerFunc(rs.handler))
	defer srv.Close()
	c := NewClient(5*time.Second, botUA).RespectRobots()
	ctx := context.Background()

	_, status, err := c.Get(ctx, srv.URL+"/private/x", nil)
	require.ErrorIs(t, err, robots.ErrDisallowed)
	assert.Zero(t, status)

	_, _, err = c.Get(ctx, srv.URL+"/jobs?page=3", nil)
	require.ErrorIs(t, err, robots.ErrDisallowed)

	body, status, err := c.Get(ctx, srv.URL+"/jobs", nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"ok":true}`, string(body))

	_, status, err = c.Post(ctx, srv.URL+"/api/search", []byte(`{"limit":20}`), map[string]string{"Content-Type": "application/json"})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)

	rs.mu.Lock()
	defer rs.mu.Unlock()
	assert.Equal(t, 1, rs.hits["/robots.txt"], "robots.txt is cached per host")
	assert.Zero(t, rs.hits["/private/x"], "a disallowed URL is never requested")
	assert.Equal(t, botUA, rs.lastUA, "robots.txt is read with the bot's identity")
	assert.JSONEq(t, `{"limit":20}`, rs.lastBody)
}

// A host whose robots.txt answers 5xx is unreachable: nothing is fetched,
// and the error says unreachable (a failure), not disallowed.
func TestRespectRobotsUnreachableHostIsSkipped(t *testing.T) {
	var jobHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		jobHits++
	}))
	defer srv.Close()
	c := NewClient(5*time.Second, botUA).RespectRobots()
	_, _, err := c.Get(context.Background(), srv.URL+"/jobs", nil)
	require.True(t, errors.Is(err, robots.ErrUnreachable), "got %v", err)
	require.False(t, errors.Is(err, robots.ErrDisallowed), "unreachable is not the site's disallow")
	assert.Zero(t, jobHits)
}

// The reachability probe obeys robots.txt too.
func TestVerifyObeysRobots(t *testing.T) {
	rs := &robotsServer{robots: "User-agent: *\nDisallow: /private\n"}
	srv := httptest.NewServer(http.HandlerFunc(rs.handler))
	defer srv.Close()
	c := NewClient(5*time.Second, botUA).RespectRobots()
	_, err := c.Verify(context.Background(), srv.URL+"/private/x")
	require.ErrorIs(t, err, robots.ErrDisallowed)
	rs.mu.Lock()
	defer rs.mu.Unlock()
	assert.Zero(t, rs.hits["/private/x"])
}

type countingDoer struct{ calls int }

func (d *countingDoer) Do(*http.Request) (*http.Response, error) {
	d.calls++
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok"))}, nil
}

// Boards whose terms forbid automated collection are refused by every
// client, before any request (robots.txt included) is sent.
func TestTermsForbiddenHostsAreNeverFetched(t *testing.T) {
	d := &countingDoer{}
	c := NewClientFromDoer(d, botUA).RespectRobots()
	for _, u := range []string{
		"https://www.jobberman.com/jobs", "https://www.jobberman.com.gh/listings/x",
		"https://www.brightermonday.co.ke/listings/y", "https://www.brightermonday.co.tz/",
	} {
		_, _, err := c.Get(context.Background(), u, nil)
		require.ErrorIs(t, err, crawlpolicy.ErrTermsForbidden, u)
		_, _, err = c.Post(context.Background(), u, []byte("{}"), nil)
		require.ErrorIs(t, err, crawlpolicy.ErrTermsForbidden, u)
		_, err = c.Verify(context.Background(), u)
		require.ErrorIs(t, err, crawlpolicy.ErrTermsForbidden, u)
	}
	assert.Zero(t, d.calls)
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
