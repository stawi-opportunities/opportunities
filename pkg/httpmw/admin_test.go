package httpmw_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

func TestRequireAdmin_SharedSecret(t *testing.T) {
	t.Parallel()
	called := false
	h := httpmw.RequireAdminFunc(httpmw.AdminAuthConfig{SharedSecret: testSecret}, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
	req.Header.Set("X-Admin-Token", testSecret)
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, called)
}

func TestRequireAdmin_WrongSecret(t *testing.T) {
	t.Parallel()
	h := httpmw.RequireAdminFunc(httpmw.AdminAuthConfig{SharedSecret: testSecret}, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("should not run")
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
	req.Header.Set("X-Admin-Token", "nope")
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
}

func TestRequireAdmin_NoConfig_FailClosed(t *testing.T) {
	t.Parallel()
	h := httpmw.RequireAdminFunc(httpmw.AdminAuthConfig{}, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("should not run")
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestRequireAdmin_AdminRole(t *testing.T) {
	t.Parallel()
	called := false
	h := httpmw.RequireAdminFunc(httpmw.AdminAuthConfig{}, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
	claims := &security.AuthenticationClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: "admin-user"},
	}
	claims.Roles = []string{"admin"}
	req = req.WithContext(claims.ClaimsToContext(req.Context()))
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, called)
}

// fakeAuthenticator accepts tokens present in its map and puts the mapped
// claims on the context, like Frame's JWT authenticator does after verifying
// signature, issuer and audience.
type fakeAuthenticator map[string]*security.AuthenticationClaims

func (f fakeAuthenticator) Authenticate(ctx context.Context, token string, _ ...security.AuthOption) (context.Context, error) {
	c, ok := f[token]
	if !ok {
		return ctx, errors.New("invalid token")
	}
	cp := *c // ClaimsToContext normalises in place; parallel subtests share the map
	return cp.ClaimsToContext(ctx), nil
}

const testAudience = "https://api.example.test/matching"

func serviceClaims(serviceName string, audience []string, roles ...string) *security.AuthenticationClaims {
	c := &security.AuthenticationClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: "profile-" + serviceName, Audience: audience},
		ServiceName:      serviceName,
	}
	c.Roles = roles
	return c
}

func TestRequireAdmin_ServiceCallers(t *testing.T) {
	t.Parallel()
	aud := []string{testAudience, "https://api.example.test/profile"}
	auth := fakeAuthenticator{
		"trustage-token":     serviceClaims("service_trustage", aud, "internal"),
		"trustage-other-aud": serviceClaims("service_trustage", []string{"https://api.example.test/files"}, "internal"),
		"trustage-no-aud":    serviceClaims("service_trustage", nil, "internal"),
		"files-token":        serviceClaims("service_files", aud, "internal"),
		"no-name-token":      serviceClaims("", aud, "internal"),
		"external-token":     serviceClaims("service_trustage", aud, "external"),
		"user-token":         serviceClaims("", aud, "user"),
		"admin-user-token":   serviceClaims("", aud, "admin"),
	}
	trustage := []string{"service_trustage"}
	tests := []struct {
		name     string
		callers  []string
		audience string
		token    string
		want     int
	}{
		{name: "listed caller with this app's audience", callers: trustage, audience: testAudience, token: "trustage-token", want: http.StatusOK},
		{name: "empty allow-list refuses every service token", audience: testAudience, token: "trustage-token", want: http.StatusForbidden},
		{name: "other internal service refused", callers: trustage, audience: testAudience, token: "files-token", want: http.StatusForbidden},
		{name: "token for another audience refused", callers: trustage, audience: testAudience, token: "trustage-other-aud", want: http.StatusForbidden},
		{name: "token without audience refused", callers: trustage, audience: testAudience, token: "trustage-no-aud", want: http.StatusForbidden},
		{name: "unset admin audience refuses service tokens", callers: trustage, token: "trustage-token", want: http.StatusForbidden},
		{name: "internal role without service name refused", callers: []string{""}, audience: testAudience, token: "no-name-token", want: http.StatusForbidden},
		{name: "external service account refused", callers: trustage, audience: testAudience, token: "external-token", want: http.StatusForbidden},
		{name: "ordinary user refused", callers: trustage, audience: testAudience, token: "user-token", want: http.StatusForbidden},
		{name: "admin role still accepted", callers: trustage, audience: testAudience, token: "admin-user-token", want: http.StatusOK},
		{name: "unverifiable token refused", callers: trustage, audience: testAudience, token: "forged", want: http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{
				Authenticator:   auth,
				SharedSecret:    testSecret,
				ServiceCallers:  tc.callers,
				ServiceAudience: tc.audience,
			}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
			req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			require.Equal(t, tc.want, rec.Code, rec.Body.String())
		})
	}
}

func TestParseServiceCallers(t *testing.T) {
	t.Parallel()
	require.Nil(t, httpmw.ParseServiceCallers(""))
	require.Equal(t, []string{"a", "b"}, httpmw.ParseServiceCallers(" a, ,b ,"))
}

const testSecret = "0123456789abcdef-admin"

func TestValidateSharedSecret(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		secret  string
		wantErr bool
	}{
		{name: "unset disables secret auth", secret: ""},
		{name: "whitespace only", secret: "   \t\n", wantErr: true},
		{name: "too short", secret: "s3cret", wantErr: true},
		{name: "short after trimming", secret: "  short-secret  \n", wantErr: true},
		{name: "16 bytes", secret: "0123456789abcdef"},
		{name: "long with trailing newline", secret: testSecret + "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := httpmw.ValidateSharedSecret("ADMIN_SHARED_SECRET", tc.secret)
			if tc.wantErr {
				require.ErrorContains(t, err, "ADMIN_SHARED_SECRET")
				require.NotContains(t, err.Error(), tc.secret, "the secret must not be logged")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestRequireAdmin_SecretEdgeCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		secret string
		header string
		value  string
		want   int
	}{
		{name: "whitespace-only secret never matches whitespace token", secret: "   ", header: "X-Admin-Token", value: "   ", want: http.StatusUnauthorized},
		{name: "weak secret is ignored", secret: "s3cret", header: "X-Admin-Token", value: "s3cret", want: http.StatusUnauthorized},
		{name: "empty bearer", secret: testSecret, header: "Authorization", value: "Bearer  ", want: http.StatusUnauthorized},
		{name: "blank X-Admin-Token", secret: testSecret, header: "X-Admin-Token", value: "  ", want: http.StatusUnauthorized},
		{name: "secret with trailing newline from a mounted file", secret: testSecret + "\n", header: "X-Admin-Token", value: testSecret, want: http.StatusOK},
		{name: "bearer secret", secret: testSecret, header: "Authorization", value: "Bearer " + testSecret, want: http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{SharedSecret: tc.secret},
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
			req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
			req.Header.Set(tc.header, tc.value)
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			require.Equal(t, tc.want, rec.Code, rec.Body.String())
		})
	}
}

func TestRequireAdmin_ConfiguredRoles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		cfg   httpmw.AdminAuthConfig
		roles []string
		want  int
	}{
		{"default rejects moderator", httpmw.AdminAuthConfig{}, []string{"moderator"}, http.StatusForbidden},
		{"configured accepts moderator", httpmw.AdminAuthConfig{Roles: []string{"admin", "moderator"}}, []string{"moderator"}, http.StatusOK},
		{"configured still rejects user", httpmw.AdminAuthConfig{Roles: []string{"admin", "moderator"}}, []string{"user"}, http.StatusForbidden},
		{"configured accepts admin", httpmw.AdminAuthConfig{Roles: []string{"admin", "moderator"}}, []string{"admin"}, http.StatusOK},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := httpmw.RequireAdminFunc(tc.cfg, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
			claims := &security.AuthenticationClaims{
				RegisteredClaims: jwt.RegisteredClaims{Subject: "actor"},
			}
			claims.Roles = tc.roles
			req = req.WithContext(claims.ClaimsToContext(req.Context()))
			rec := httptest.NewRecorder()
			h(rec, req)
			require.Equal(t, tc.want, rec.Code)
		})
	}
}
