package httpmw_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v2/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

func TestRequireAdmin_SharedSecret(t *testing.T) {
	t.Parallel()
	called := false
	h := httpmw.RequireAdminFunc(httpmw.AdminAuthConfig{SharedSecret: "s3cret"}, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/_admin/x", nil)
	req.Header.Set("X-Admin-Token", "s3cret")
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, called)
}

func TestRequireAdmin_WrongSecret(t *testing.T) {
	t.Parallel()
	h := httpmw.RequireAdminFunc(httpmw.AdminAuthConfig{SharedSecret: "s3cret"}, func(w http.ResponseWriter, r *http.Request) {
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

func serviceClaims(serviceName string, roles ...string) *security.AuthenticationClaims {
	c := &security.AuthenticationClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: "profile-" + serviceName},
		ServiceName:      serviceName,
	}
	c.Roles = roles
	return c
}

func TestRequireAdmin_ServiceCallers(t *testing.T) {
	t.Parallel()
	auth := fakeAuthenticator{
		"trustage-token":   serviceClaims("service_trustage", "internal"),
		"files-token":      serviceClaims("service_files", "internal"),
		"no-name-token":    serviceClaims("", "internal"),
		"external-token":   serviceClaims("partner_bot", "external"),
		"user-token":       serviceClaims("", "user"),
		"admin-user-token": serviceClaims("", "admin"),
	}
	tests := []struct {
		name    string
		callers []string
		token   string
		want    int
	}{
		{name: "internal service, no allow-list", token: "trustage-token", want: http.StatusOK},
		{name: "internal service in allow-list", callers: []string{"service_trustage"}, token: "trustage-token", want: http.StatusOK},
		{name: "internal service not in allow-list", callers: []string{"service_trustage"}, token: "files-token", want: http.StatusForbidden},
		{name: "internal role without service name is not a service", token: "no-name-token", want: http.StatusForbidden},
		{name: "external service account", token: "external-token", want: http.StatusForbidden},
		{name: "ordinary user", token: "user-token", want: http.StatusForbidden},
		{name: "admin role still accepted", callers: []string{"service_trustage"}, token: "admin-user-token", want: http.StatusOK},
		{name: "unverifiable token", token: "forged", want: http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := httpmw.RequireAdmin(httpmw.AdminAuthConfig{
				Authenticator:  auth,
				SharedSecret:   "s3cret",
				ServiceCallers: tc.callers,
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
