package main

import (
	"context"
	"errors"
	"net/http"
	"strings"

	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/security/authorizer"
	"github.com/pitabwire/util"
)

// permissionChecker is the Keto check the admin gate runs
// (*authorizer.FunctionChecker in production).
type permissionChecker interface {
	Check(ctx context.Context, permission string) error
}

// authorizationConfig is the part of Frame's config the gate checks.
type authorizationConfig interface {
	GetAuthorizationMode() string
	AuthorizationServiceCanRead() bool
}

// adminAuthz is the admin gate's optional second factor: a Keto permission
// check on the operator's own profile, after the JWT admin role. With it a
// revoked admin loses the admin surface at once, instead of when their JWT
// (which still carries the admin role) expires.
type adminAuthz struct {
	// authenticator verifies the operator's JWT (signature, issuer, expiry)
	// and puts its claims on the request context. The edge gateway does not
	// verify tokens, so without it every admin route answers 401.
	authenticator security.Authenticator
	checker       permissionChecker
	permission    string
}

// adminGate is configured once in main, before any route is registered
// (configureAdminGate). The zero value checks the JWT admin role only.
var adminGate adminAuthz

// configureAdminGate turns the Keto check on. A configured namespace with no
// authorizer is a deployment error: the api refuses to start rather than
// serve the admin surface without the check it was told to run.
//
// authzCfg is the service's authorization config: with a namespace set, Keto
// must be in enforced mode with a read URI. (Frame always returns an
// authorizer, and in disabled mode it allows every check, so the config is
// what decides whether the check is real.)
func configureAdminGate(ctx context.Context, sec security.Manager, authzCfg authorizationConfig, namespace, permission string) error {
	if sec != nil {
		adminGate.authenticator = sec.GetAuthenticator(ctx)
	}
	if adminGate.authenticator == nil {
		util.Log(ctx).Error("admin gate: no OIDC authenticator configured; every admin route answers 401")
	}
	namespace = strings.TrimSpace(namespace)
	if namespace == "" {
		util.Log(ctx).Warn("admin gate: ADMIN_KETO_NAMESPACE unset; admin routes check the JWT admin role only")
		return nil
	}
	if authzCfg == nil || authzCfg.GetAuthorizationMode() == fconfig.AuthorizationModeDisabled {
		return errors.New("admin gate: ADMIN_KETO_NAMESPACE is set but AUTHORIZATION_MODE is disabled (every check would pass)")
	}
	if !authzCfg.AuthorizationServiceCanRead() {
		return errors.New("admin gate: ADMIN_KETO_NAMESPACE is set but AUTHORIZATION_SERVICE_READ_URI is empty")
	}
	var authz security.Authorizer
	if sec != nil {
		authz = sec.GetAuthorizer(ctx)
	}
	if authz == nil {
		return errors.New("admin gate: ADMIN_KETO_NAMESPACE is set but no Keto authorizer is configured (AUTHORIZATION_SERVICE_READ_URI)")
	}
	if strings.TrimSpace(permission) == "" {
		return errors.New("admin gate: ADMIN_KETO_PERMISSION is empty")
	}
	adminGate.checker = authorizer.NewFunctionChecker(authz, namespace)
	adminGate.permission = permission
	util.Log(ctx).WithField("namespace", namespace).WithField("permission", permission).
		Info("admin gate: Keto permission check enabled")
	return nil
}

// authenticate verifies the Bearer token unless claims are already on the
// context (tests, or a middleware that verified upstream). A token that does
// not verify is refused: an unverified role is never trusted.
func (g adminAuthz) authenticate(r *http.Request) (*http.Request, bool) {
	if security.ClaimsFromContext(r.Context()) != nil {
		return r, true
	}
	if g.authenticator == nil {
		return r, false
	}
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if token == "" {
		return r, false
	}
	ctx, err := g.authenticator.Authenticate(r.Context(), token)
	if err != nil {
		util.Log(r.Context()).WithError(err).Debug("admin gate: token did not verify")
		return r, false
	}
	return r.WithContext(ctx), security.ClaimsFromContext(ctx) != nil
}

// authorize runs the Keto check. It writes the error response and returns
// false when the caller may not proceed. Keto being unreachable fails closed
// (503), never open.
func (g adminAuthz) authorize(w http.ResponseWriter, r *http.Request) bool {
	if g.checker == nil {
		return true
	}
	err := g.checker.Check(r.Context(), g.permission)
	switch {
	case err == nil:
		return true
	case errors.Is(err, authorizer.ErrPermissionDenied),
		errors.Is(err, authorizer.ErrInvalidSubject),
		errors.Is(err, authorizer.ErrInvalidObject):
		writeError(w, http.StatusForbidden, "forbidden", "admin permission required")
	default:
		util.Log(r.Context()).WithError(err).Error("admin gate: Keto check failed")
		writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "authorization service unavailable; retry shortly")
	}
	return false
}

// adminActor is the operator's profile id from the verified JWT claims (the
// audit log's "who"). Empty when there are no claims.
func adminActor(r *http.Request) string {
	if c := security.ClaimsFromContext(r.Context()); c != nil {
		return c.GetProfileID()
	}
	return ""
}
