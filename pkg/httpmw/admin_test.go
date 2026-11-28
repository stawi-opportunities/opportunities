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
		"trustage-token":     serviceClaims("trustage", aud, "internal"),
		"trustage-other-aud": serviceClaims("trustage", []string{"https://api.example.test/files"}, "internal"),
		"trustage-no-aud":    serviceClaims("trustage", nil, "internal"),
		"files-token":        serviceClaims("service_files", aud, "internal"),
		"no-name-token":      serviceClaims("", aud, "internal"),
		"external-token":     serviceClaims("trustage", aud, "external"),
		"user-token":         serviceClaims("", aud, "user"),
		"admin-user-token":   serviceClaims("", aud, "admin"),
	}
	trustage := []string{"trustage"}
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
				SharedSecret:    "s3cret",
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
