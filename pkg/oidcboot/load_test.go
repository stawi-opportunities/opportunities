package oidcboot_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	fconfig "github.com/pitabwire/frame/v2/config"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/oidcboot"
)

const testJWKS = `{"keys":[{"kty":"RSA","kid":"k1","use":"sig","n":"sXch","e":"AQAB"}]}`

type appConfig struct {
	fconfig.ConfigurationDefault
	Extra string `env:"OIDCBOOT_TEST_EXTRA" envDefault:"default-extra"`
}

// fakeIssuer serves OIDC discovery and JWKS. failFirst discovery requests
// answer 503 before it starts succeeding; jwks overrides the JWKS body.
type fakeIssuer struct {
	srv           *httptest.Server
	discoveryHits atomic.Int32
	failFirst     int32
	jwks          string
}

func newFakeIssuer(t *testing.T, failFirst int32, jwks string) *fakeIssuer {
	t.Helper()
	fi := &fakeIssuer{failFirst: failFirst, jwks: jwks}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		if fi.discoveryHits.Add(1) <= fi.failFirst {
			http.Error(w, "warming up", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":         fi.srv.URL,
			"jwks_uri":       fi.srv.URL + "/jwks.json",
			"token_endpoint": fi.srv.URL + "/oauth2/token",
		})
	})
	mux.HandleFunc("GET /jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(fi.jwks))
	})
	fi.srv = httptest.NewServer(mux)
	t.Cleanup(fi.srv.Close)
	return fi
}

func fastRetry() []oidcboot.Option {
	return []oidcboot.Option{
		oidcboot.WithAttempts(4),
		oidcboot.WithBackoff(5*time.Millisecond, 20*time.Millisecond),
	}
}

func TestLoad_WithoutOAuth2ServiceURI_ParsesEnvOnly(t *testing.T) {
	t.Setenv("OAUTH2_SERVICE_URI", "")
	t.Setenv("OIDCBOOT_TEST_EXTRA", "from-env")

	cfg, err := oidcboot.Load[appConfig](context.Background(), fastRetry()...)

	require.NoError(t, err)
	require.Equal(t, "from-env", cfg.Extra)
	require.Empty(t, cfg.GetOauth2WellKnownJwkData(), "no issuer configured, nothing must be fetched")
}

func TestLoad_LoadsDiscoveryAndJWKS(t *testing.T) {
	fi := newFakeIssuer(t, 0, testJWKS)
	t.Setenv("OAUTH2_SERVICE_URI", fi.srv.URL)
	t.Setenv("OAUTH2_RESOURCE_AUDIENCE", "https://api.example.test/matching")

	cfg, err := oidcboot.Load[appConfig](context.Background(), fastRetry()...)

	require.NoError(t, err)
	require.JSONEq(t, testJWKS, cfg.GetOauth2WellKnownJwkData())
	require.Equal(t, fi.srv.URL+"/jwks.json", cfg.GetOauth2WellKnownJwk())
	require.Equal(t, fi.srv.URL, cfg.GetVerificationIssuer())
	require.Equal(t, fi.srv.URL+"/oauth2/token", cfg.GetOauth2TokenEndpoint())
}

func TestLoad_RetriesUntilDiscoveryAnswers(t *testing.T) {
	fi := newFakeIssuer(t, 2, testJWKS)
	t.Setenv("OAUTH2_SERVICE_URI", fi.srv.URL)
	t.Setenv("OAUTH2_RESOURCE_AUDIENCE", "https://api.example.test/matching")

	cfg, err := oidcboot.Load[appConfig](context.Background(), fastRetry()...)

	require.NoError(t, err)
	require.Equal(t, int32(3), fi.discoveryHits.Load(), "two 503s then success")
	require.NotEmpty(t, cfg.GetOauth2WellKnownJwkData())
}

func TestLoad_FailsWhenDiscoveryNeverAnswers(t *testing.T) {
	fi := newFakeIssuer(t, 1000, testJWKS)
	t.Setenv("OAUTH2_SERVICE_URI", fi.srv.URL)
	t.Setenv("OAUTH2_RESOURCE_AUDIENCE", "https://api.example.test/matching")

	_, err := oidcboot.Load[appConfig](context.Background(), fastRetry()...)

	require.Error(t, err)
	require.ErrorContains(t, err, "after 4 attempts")
	require.Equal(t, int32(4), fi.discoveryHits.Load())
}

func TestLoad_FailsOnEmptyJWKS(t *testing.T) {
	tests := []struct {
		name string
		jwks string
	}{
		{name: "empty body", jwks: ""},
		{name: "no keys", jwks: `{"keys":[]}`},
		{name: "not json", jwks: `<html>login</html>`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fi := newFakeIssuer(t, 0, tc.jwks)
			t.Setenv("OAUTH2_SERVICE_URI", fi.srv.URL)
			t.Setenv("OAUTH2_RESOURCE_AUDIENCE", "https://api.example.test/matching")

			_, err := oidcboot.Load[appConfig](context.Background(), fastRetry()...)

			require.ErrorContains(t, err, "JWKS")
		})
	}
}

func TestLoad_ConfigErrorFailsFastWithoutRetry(t *testing.T) {
	// Discovery works but OAUTH2_RESOURCE_AUDIENCE is missing, which Frame
	// rejects once the issuer is known. Retrying cannot fix that.
	fi := newFakeIssuer(t, 0, testJWKS)
	t.Setenv("OAUTH2_SERVICE_URI", fi.srv.URL)
	t.Setenv("OAUTH2_RESOURCE_AUDIENCE", "")

	_, err := oidcboot.Load[appConfig](context.Background(), fastRetry()...)

	require.ErrorContains(t, err, "resource audience")
	require.Equal(t, int32(1), fi.discoveryHits.Load())
}

func TestLoad_StopsOnContextCancel(t *testing.T) {
	fi := newFakeIssuer(t, 1000, testJWKS)
	t.Setenv("OAUTH2_SERVICE_URI", fi.srv.URL)
	t.Setenv("OAUTH2_RESOURCE_AUDIENCE", "https://api.example.test/matching")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := oidcboot.Load[appConfig](ctx,
		oidcboot.WithAttempts(100), oidcboot.WithBackoff(time.Second, time.Second))

	require.ErrorIs(t, err, context.Canceled)
}
