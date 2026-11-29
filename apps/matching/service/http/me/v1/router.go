package v1

import (
	"net/http"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// Mount registers every Phase-4 extension-facing route under /api/me/*.
// Mutating routes are wrapped in Idempotency. The `auth` wrapper is
// supplied by the caller so production can layer JWT verification
// (httpmw.NewCandidateAuth(authenticator)) while tests pass
// httpmw.NewCandidateAuth(nil) for X-Candidate-ID header auth.
// A nil auth defaults to NewCandidateAuth(nil) (header-allow for tests).
func Mount(mux *http.ServeMux, deps *Deps, auth func(http.Handler) http.Handler) {
	idem := func(group string, h http.Handler) http.Handler {
		return httpmw.Idempotency(httpmw.IdempotencyConfig{
			Store: deps.IdempotencyStore, RouteGroup: group,
		}, h)
	}
	if auth == nil {
		auth = httpmw.NewCandidateAuth(nil)
	}

	mux.Handle("GET /api/me", auth(meHandler(deps)))

	mux.Handle("GET /api/me/matches", auth(listMatches(deps)))
	mux.Handle("POST /api/me/matches/refresh", auth(idem("matches.refresh", refreshMatches(deps))))
	mux.Handle("GET /api/me/matches/empty-state", auth(EmptyStateHandler(deps)))
	mux.Handle("POST /api/me/matches/widen", auth(idem("matches.widen", WidenHandler(deps))))
	mux.Handle("GET /api/me/matches/{match_id}", auth(getMatch(deps)))
	mux.Handle("POST /api/me/matches/{match_id}/dismiss",
		auth(idem("matches.dismiss", dismissMatch(deps))))
	mux.Handle("POST /api/me/matches/{match_id}/view", auth(viewMatch(deps)))

	mux.Handle("GET /api/me/rules", auth(getRules(deps)))
	mux.Handle("PUT /api/me/rules", auth(idem("rules.put", putRules(deps))))

	mux.Handle("GET /api/me/notifications", auth(getNotifications(deps)))
	mux.Handle("PUT /api/me/notifications", auth(idem("notifications.put", putNotifications(deps))))

	mux.Handle("GET /api/me/profile-fields", auth(profileFields(deps)))
	mux.Handle("PUT /api/me/profile-fields", auth(idem("profile-fields.put", putProfileFields(deps))))
}
