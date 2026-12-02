package httpmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// The talent routes take only a named peer service's own token: no admin
// user, no shared secret, no candidate.
func TestRequireServiceCaller(t *testing.T) {
	t.Parallel()
	aud := []string{testAudience}
	auth := fakeAuthenticator{
		"ats-token":        serviceClaims("service_ats", aud, "internal"),
		"ats-other-aud":    serviceClaims("service_ats", []string{"https://api.example.test/files"}, "internal"),
		"trustage-token":   serviceClaims("service_trustage", aud, "internal"),
		"admin-user-token": serviceClaims("", aud, "admin"),
		"user-token":       serviceClaims("", aud, "user"),
	}
	ats := []string{"service_ats"}
	tests := []struct {
		name    string
		auth    fakeAuthenticator
		callers []string
		token   string
		want    int
	}{
		{"the ATS with this app's audience", auth, ats, "ats-token", http.StatusOK},
		{"the ATS for another audience", auth, ats, "ats-other-aud", http.StatusForbidden},
		{"another internal service", auth, ats, "trustage-token", http.StatusForbidden},
		{"an admin user", auth, ats, "admin-user-token", http.StatusForbidden},
		{"a candidate", auth, ats, "user-token", http.StatusForbidden},
		{"no token", auth, ats, "", http.StatusUnauthorized},
		{"forged token (Frame refuses it)", auth, ats, "forged", http.StatusForbidden},
		{"empty allow-list", auth, nil, "ats-token", http.StatusForbidden},
		{"no authenticator", nil, ats, "ats-token", http.StatusUnauthorized},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var a fakeAuthenticator
			if tc.auth != nil {
				a = tc.auth
			}
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
			var h http.Handler
			if a == nil {
				h = httpmw.RequireServiceCaller(nil, tc.callers, testAudience, next)
			} else {
				h = httpmw.RequireServiceCaller(a, tc.callers, testAudience, next)
			}
			req := httptest.NewRequest(http.MethodGet, "/_internal/talent", nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, tc.want, rec.Code, rec.Body.String())
		})
	}
}
