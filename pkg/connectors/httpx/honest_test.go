package httpx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

const botUA = "opportunities-bot/2.0 (+https://stawicv.com)"

// A request made with WithPlain carries the crawler's own User-Agent and
// none of the browser header bundle.
func TestWithPlainSendsOnlyTheBotIdentity(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	c := NewClient(5*time.Second, botUA)

	_, _, err := c.Get(WithPlain(context.Background()), srv.URL, map[string]string{"Accept": "application/json"})
	require.NoError(t, err)
	assert.Equal(t, botUA, got.Get("User-Agent"))
	assert.Equal(t, "application/json", got.Get("Accept"))
	for _, h := range []string{"Sec-Ch-Ua", "Sec-Fetch-Mode", "Accept-Language", "Upgrade-Insecure-Requests"} {
		assert.Emptyf(t, got.Get(h), "plain request must not send %s", h)
	}

	_, _, err = c.Get(context.Background(), srv.URL, nil)
	require.NoError(t, err)
	assert.NotEqual(t, botUA, got.Get("User-Agent"), "without WithPlain the client still emulates a browser")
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

// A host whose robots.txt answers 5xx is unreachable: nothing is fetched.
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
	require.True(t, errors.Is(err, robots.ErrDisallowed), "got %v", err)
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
