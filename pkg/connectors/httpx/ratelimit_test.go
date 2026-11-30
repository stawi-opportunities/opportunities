package httpx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// A host answering 429 asks the crawler to slow down. A page still 429
// after the client's retries fails with crawlpolicy.ErrRateLimited; a
// robots.txt answering 429 is asked again with back-off, and while it keeps
// answering 429 the host is rate-limited, never "unreachable".
func TestRateLimitedHosts(t *testing.T) {
	t.Run("page", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		_, status, err := NewClient(0, botUA).Get(context.Background(), srv.URL+"/jobs", nil)
		require.Equal(t, http.StatusTooManyRequests, status)
		require.ErrorIs(t, err, crawlpolicy.ErrRateLimited)
	})
	t.Run("robots.txt recovers after back-off", func(t *testing.T) {
		var robotsCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/robots.txt" {
				if robotsCalls.Add(1) <= 2 {
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = fmt.Fprint(w, "User-agent: *\nAllow: /\n")
				return
			}
			_, _ = fmt.Fprint(w, "ok")
		}))
		defer srv.Close()
		_, _, err := NewClient(0, botUA).RespectRobots().Get(context.Background(), srv.URL+"/jobs", nil)
		require.NoError(t, err)
		require.EqualValues(t, 3, robotsCalls.Load())
	})
	t.Run("robots.txt keeps answering 429", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		_, _, err := NewClient(0, botUA).RespectRobots().Get(context.Background(), srv.URL+"/jobs", nil)
		require.ErrorIs(t, err, crawlpolicy.ErrRateLimited)
		require.ErrorIs(t, err, robots.ErrRateLimited)
		require.NotErrorIs(t, err, robots.ErrUnreachable, "not counted as unreachable")
	})
}
