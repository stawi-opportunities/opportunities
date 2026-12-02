package httpmw

import (
	"net/http"

	"github.com/pitabwire/frame/v3/security"
	securityhttp "github.com/pitabwire/frame/v3/security/interceptors/httptor"
)

// RequireServiceCaller gates a service-to-service route on a verified
// internal service token from one of callers (by its service_name claim)
// whose audience includes audience. Unlike RequireAdmin it accepts no
// shared secret and no admin user: the route is for named peer services
// only. Empty callers or audience, or a nil authenticator, reject every
// request (fail closed).
func RequireServiceCaller(authenticator security.Authenticator, callers []string, audience string, next http.Handler) http.Handler {
	core := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := security.ClaimsFromContext(r.Context())
		if claims == nil {
			ProblemJSON(w, http.StatusUnauthorized, "unauthorized", "service authentication required")
			return
		}
		if !isAllowedServiceCaller(claims, callers, audience) {
			ProblemJSON(w, http.StatusForbidden, "forbidden", "caller is not an allowed internal service")
			return
		}
		next.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authenticator == nil || bearerToken(r) == "" {
			ProblemJSON(w, http.StatusUnauthorized, "unauthorized", "service authentication required")
			return
		}
		securityhttp.AuthenticationMiddleware(core, authenticator).ServeHTTP(w, r)
	})
}
