package httpmw

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/pitabwire/frame/v3/security"
	securityhttp "github.com/pitabwire/frame/v3/security/interceptors/httptor"
)

// AdminAuthConfig configures RequireAdmin.
type AdminAuthConfig struct {
	// Authenticator verifies JWTs when non-nil. Claims must include the
	// "admin" role.
	Authenticator security.Authenticator
	// SharedSecret accepts X-Admin-Token / Authorization: Bearer <secret>
	// for machine callers (Trustage cron). Empty disables secret auth.
	SharedSecret string
	// ServiceCallers lists the internal platform services allowed to call
	// admin routes with their own service token (Trustage steps declared
	// with auth mode "service"), by the token's service_name claim. A token
	// is accepted only when it carries the "internal" role, a listed
	// service_name (the identity token hook sets service_name only for
	// internal service accounts) and ServiceAudience. Empty allows no
	// service callers (fail closed).
	ServiceCallers []string
	// ServiceAudience is this app's own resource audience
	// (OAUTH2_RESOURCE_AUDIENCE). Service tokens must list it in aud. Empty
	// allows no service callers.
	ServiceAudience string
	// Roles are the verified JWT roles accepted by the admin gate (default
	// "admin"). A surface that also accepts moderators adds "moderator" here;
	// the caller's role still comes from a verified token only.
	Roles []string
	// AllowUnauthenticated is for unit tests only. Never set in production.
	AllowUnauthenticated bool
}

// ParseServiceCallers splits a comma-separated ADMIN_SERVICE_CALLERS value.
func ParseServiceCallers(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isAllowedServiceCaller(claims *security.AuthenticationClaims, allowed []string, audience string) bool {
	if claims == nil || len(allowed) == 0 || strings.TrimSpace(audience) == "" || !claims.IsInternalSystem() {
		return false
	}
	name := strings.TrimSpace(claims.GetServiceName())
	if name == "" || !slices.Contains(allowed, name) {
		return false
	}
	return slices.Contains(claims.Audience, audience)
}

// RequireAdmin gates a handler on any of:
//  1. a shared secret in X-Admin-Token / Authorization Bearer,
//  2. a verified JWT with the "admin" role, or
//  3. a verified internal service token accepted by ServiceCallers
//     (Trustage workflow steps with auth mode "service").
//
// Shared-secret checks run BEFORE JWT middleware so Trustage callers that
// only present X-Admin-Token are not rejected by the JWT verifier.
//
// If neither authenticator nor shared secret is configured and
// AllowUnauthenticated is false, every request is rejected with 401 so
// misconfigured deploys fail closed rather than open.
func RequireAdmin(cfg AdminAuthConfig, next http.Handler) http.Handler {
	// A blank or weak secret never authenticates (ValidateSharedSecret
	// rejects it at startup; this is the backstop).
	secret := strings.TrimSpace(cfg.SharedSecret)
	if ValidateSharedSecret("shared secret", secret) != nil {
		secret = ""
	}
	matchesSecret := func(token string) bool {
		return secret != "" && token != "" &&
			subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
	}

	core := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Shared secret path (Trustage / internal automation) — no JWT required.
		if secret != "" {
			token, viaHeader := presentedSecret(r)
			if matchesSecret(token) {
				next.ServeHTTP(w, r)
				return
			}
			// If the request only had a secret attempt (no Bearer JWT shape),
			// fail here rather than falling through to JWT.
			if viaHeader && token != "" {
				ProblemJSON(w, http.StatusForbidden, "forbidden", "invalid admin token")
				return
			}
		}

		// JWT admin role path — claims must already be on context (see wrapper).
		claims := security.ClaimsFromContext(r.Context())
		if claims != nil && hasAllowedRole(claims.GetRoles(), cfg.Roles) {
			next.ServeHTTP(w, r)
			return
		}
		if isAllowedServiceCaller(claims, cfg.ServiceCallers, cfg.ServiceAudience) {
			next.ServeHTTP(w, r)
			return
		}

		if cfg.AllowUnauthenticated {
			next.ServeHTTP(w, r)
			return
		}

		if claims == nil {
			ProblemJSON(w, http.StatusUnauthorized, "unauthorized", "admin authentication required")
			return
		}
		ProblemJSON(w, http.StatusForbidden, "forbidden", "admin role, allowed internal service, or valid admin token required")
	})

	// Outer handler: accept shared secret without JWT; otherwise optionally
	// run JWT verification so role checks see claims.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token, _ := presentedSecret(r); matchesSecret(token) {
			next.ServeHTTP(w, r)
			return
		}

		if cfg.Authenticator != nil && bearerToken(r) != "" {
			// Only invoke JWT middleware when a non-empty Bearer token is
			// present and it is not the shared secret (handled above).
			securityhttp.AuthenticationMiddleware(core, cfg.Authenticator).ServeHTTP(w, r)
			return
		}

		core.ServeHTTP(w, r)
	})
}

// minSharedSecretBytes is the shortest shared secret accepted.
const minSharedSecretBytes = 16

// ValidateSharedSecret checks an admin shared secret at startup. Empty means
// secret auth is disabled and is valid. A whitespace-only value or one
// shorter than 16 bytes after trimming is rejected. name (the env var) is
// used in the error; the secret itself never is.
func ValidateSharedSecret(name, secret string) error {
	if secret == "" {
		return nil
	}
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return fmt.Errorf("%s is set but blank; unset it to disable shared-secret admin auth", name)
	}
	if len(trimmed) < minSharedSecretBytes {
		return fmt.Errorf("%s is too short (%d bytes; at least %d required)", name, len(trimmed), minSharedSecretBytes)
	}
	return nil
}

// presentedSecret returns the trimmed admin secret a request presents:
// X-Admin-Token, else the Bearer token. viaHeader reports X-Admin-Token.
func presentedSecret(r *http.Request) (token string, viaHeader bool) {
	if t := strings.TrimSpace(r.Header.Get("X-Admin-Token")); t != "" {
		return t, true
	}
	return bearerToken(r), false
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
}

// RequireAdminFunc is RequireAdmin for http.HandlerFunc registrations.
func RequireAdminFunc(cfg AdminAuthConfig, next http.HandlerFunc) http.HandlerFunc {
	wrapped := RequireAdmin(cfg, next)
	return func(w http.ResponseWriter, r *http.Request) {
		wrapped.ServeHTTP(w, r)
	}
}

func containsRole(roles []string, want string) bool {
	for _, r := range roles {
		if r == want {
			return true
		}
	}
	return false
}

// hasAllowedRole reports whether roles holds any of allowed; an empty
// allowed list means only "admin".
func hasAllowedRole(roles, allowed []string) bool {
	if len(allowed) == 0 {
		return containsRole(roles, "admin")
	}
	for _, want := range allowed {
		if containsRole(roles, want) {
			return true
		}
	}
	return false
}
