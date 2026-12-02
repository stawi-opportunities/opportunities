package business

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProviderClient_FallbackIsATimedSharedClient(t *testing.T) {
	got := providerClient(nil)
	require.NotNil(t, got)
	require.NotSame(t, http.DefaultClient, got, "http.DefaultClient has no timeout")
	require.Equal(t, ProviderHTTPTimeout, got.Timeout, "timeout fixed at construction")
	require.Same(t, got, providerClient(nil), "the fallback is built once")

	injected := &http.Client{Timeout: time.Second}
	require.Same(t, injected, providerClient(injected), "an injected client wins")
}

// With no injected client, every provider call path (JSON helper and the
// CalDAV REPORT/PUT/DELETE) sends only the connection's own credentials to
// the third party: no service bearer is attached on top.
func TestProviderFallbackClient_NeverAddsServiceBearer(t *testing.T) {
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()

	_, err := httpDoJSON(context.Background(), nil, http.MethodGet, srv.URL, "connection-token", nil, nil)
	require.NoError(t, err)
	_, err = httpDoJSON(context.Background(), nil, http.MethodGet, srv.URL, "", nil, nil)
	require.NoError(t, err)

	require.Equal(t, []string{"Bearer connection-token", ""}, auths)
}
