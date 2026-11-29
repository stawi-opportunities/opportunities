package httpx

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewPublicNoRedirectClient_ReturnsRedirectUnfollowed(t *testing.T) {
	c := NewPublicNoRedirectClient(5 * time.Second)
	// The guard refuses loopback, so the redirect behaviour is checked on the
	// policy itself and the dial on a real request.
	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	require.ErrorIs(t, c.CheckRedirect(req, nil), http.ErrUseLastResponse)
	require.Equal(t, 5*time.Second, c.Timeout)
}

func TestNewPublicNoRedirectClient_RefusesNonPublicAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	c := NewPublicNoRedirectClient(5 * time.Second)
	for _, target := range []string{
		srv.URL,                      // 127.0.0.1
		"http://localhost:" + port,   // a name that resolves to loopback (DNS rebinding shape)
		"http://[::1]:" + port + "/", // IPv6 loopback
		"http://169.254.169.254/latest/meta-data/", // cloud metadata
		"http://10.0.0.1/",
	} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
		require.NoError(t, err)
		resp, err := c.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err, target)
		require.True(t, errors.Is(err, ErrNonPublicAddress), "%s: %v", target, err)
	}
}
