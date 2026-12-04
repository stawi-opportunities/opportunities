package httpmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// A public route personalised for signed-in callers: a verified token
// names the caller; no token, a bad one, or a spoofed header serves the
// request anonymously and is never refused.
func TestOptionalCandidateAuth(t *testing.T) {
	t.Parallel()
	auth := fakeAuthenticator{"good": {RegisteredClaims: jwt.RegisteredClaims{Subject: "prof_1"}}}
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := httpmw.ProfileIDFromContextOptional(r.Context())
		_, _ = w.Write([]byte("id=" + id))
	})
	cases := []struct {
		name, authz, header string
		authenticator       security.Authenticator
		want                string
	}{
		{"verified token", "Bearer good", "", auth, "id=prof_1"},
		{"no token", "", "", auth, "id="},
		{"invalid token served anonymously", "Bearer bad", "", auth, "id="},
		{"not a bearer", "Basic Zm9vOmJhcg==", "", auth, "id="},
		{"header ignored with an authenticator", "", "prof_spoof", auth, "id="},
		{"dev: header trusted without an authenticator", "", "prof_dev", nil, "id=prof_dev"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
			if tc.authz != "" {
				req.Header.Set("Authorization", tc.authz)
			}
			if tc.header != "" {
				req.Header.Set("X-Profile-ID", tc.header)
			}
			rec := httptest.NewRecorder()
			httpmw.OptionalCandidateAuth(tc.authenticator)(echo).ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.want, rec.Body.String())
		})
	}
}
