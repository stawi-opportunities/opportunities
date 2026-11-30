package httpmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

func TestCORS_AllowList(t *testing.T) {
	t.Parallel()
	allowed, err := httpmw.ParseOrigins("https://opportunities.example.org, https://*.example.org ,")
	require.NoError(t, err)
	tests := []struct {
		name        string
		method      string
		origin      string
		wantStatus  int
		wantAllowed bool
		wantNext    bool
	}{
		{name: "exact origin", method: http.MethodPost, origin: "https://opportunities.example.org", wantStatus: 200, wantAllowed: true, wantNext: true},
		{name: "wildcard subdomain", method: http.MethodPost, origin: "https://ats.example.org", wantStatus: 200, wantAllowed: true, wantNext: true},
		{name: "nested subdomain", method: http.MethodPost, origin: "https://a.b.example.org", wantStatus: 200, wantAllowed: true, wantNext: true},
		{name: "foreign origin gets no CORS headers", method: http.MethodPost, origin: "https://evil.test", wantStatus: 200, wantNext: true},
		{name: "suffix trick", method: http.MethodPost, origin: "https://evilexample.org", wantStatus: 200, wantNext: true},
		{name: "scheme mismatch", method: http.MethodPost, origin: "http://ats.example.org", wantStatus: 200, wantNext: true},
		{name: "bare apex does not match wildcard", method: http.MethodPost, origin: "https://example.org", wantStatus: 200, wantNext: true},
		{name: "null origin", method: http.MethodPost, origin: "null", wantStatus: 200, wantNext: true},
		{name: "no origin (server-to-server)", method: http.MethodPost, wantStatus: 200, wantNext: true},
		{name: "preflight allowed", method: http.MethodOptions, origin: "https://ats.example.org", wantStatus: http.StatusNoContent, wantAllowed: true},
		{name: "preflight refused", method: http.MethodOptions, origin: "https://evil.test", wantStatus: http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nextCalled := false
			h := httpmw.CORS(allowed, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				nextCalled = true
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(tc.method, "/ats.v1.AtsService/ListJobs", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.method == http.MethodOptions {
				req.Header.Set("Access-Control-Request-Method", http.MethodPost)
			}
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			require.Equal(t, tc.wantStatus, rec.Code)
			require.Equal(t, tc.wantNext, nextCalled)
			require.Contains(t, rec.Header().Values("Vary"), "Origin")
			if tc.wantAllowed {
				require.Equal(t, tc.origin, rec.Header().Get("Access-Control-Allow-Origin"))
				require.Equal(t, "true", rec.Header().Get("Access-Control-Allow-Credentials"))
			} else {
				require.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
				require.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
			}
		})
	}
}

func TestCORS_EmptyAllowListSetsNoHeaders(t *testing.T) {
	t.Parallel()
	h := httpmw.CORS(nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req.Header.Set("Origin", "https://anything.test")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
}

func TestParseOrigins_Validation(t *testing.T) {
	t.Parallel()
	valid := []string{
		"",
		"https://opportunities.example.org",
		"http://localhost:5173",
		"https://opportunities.example.org/",
		"https://*.example.org",
		"https://*.stawi.co.ke",
	}
	for _, raw := range valid {
		_, err := httpmw.ParseOrigins(raw)
		require.NoError(t, err, raw)
	}
	invalid := []string{
		"*",
		"opportunities.example.org",
		"ftp://example.org",
		"https://",
		"https://example.org/path",
		"https://example.org?x=1",
		"https://user@example.org",
		"http://*.example.org",
		"https://*.org",
		"https://*",
		"https://*.*.example.org",
		"https://a*.example.org",
		"https://*.example.org:8443x",
	}
	for _, raw := range invalid {
		_, err := httpmw.ParseOrigins(raw)
		require.Error(t, err, raw)
		require.ErrorContains(t, err, "CORS_ALLOWED_ORIGINS")
	}
}

// Hire sends the workspace on every employer call: a preflight must allow it.
func TestCORS_PreflightAllowsWorkspaceHeader(t *testing.T) {
	t.Parallel()
	allowed, err := httpmw.ParseOrigins("https://stawicv.com")
	require.NoError(t, err)
	h := httpmw.CORS(allowed, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	req := httptest.NewRequest(http.MethodOptions, "/ats.v1.AtsService/ListJobs", nil)
	req.Header.Set("Origin", "https://stawicv.com")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "x-workspace-id, idempotency-key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Contains(t, rec.Header().Get("Access-Control-Allow-Headers"), "X-Workspace-Id")
	require.Contains(t, rec.Header().Get("Access-Control-Allow-Headers"), "Idempotency-Key")
}
