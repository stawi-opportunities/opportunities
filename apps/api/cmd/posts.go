// apps/api/cmd/posts.go
//
// Free posts (households and small businesses) for signed-in users:
//
//	GET /posts/status?ids=a,b,c — the caller's own posts' catalog state
//
// It requires a verified JWT (httpmw.NewCandidateAuth) and is never cached
// (Cache-Control: no-store). Posts show no contact details: seekers apply
// on the site and the poster manages applicants in Stawi CV Hire.
package main

import (
	"context"
	"net/http"
	"strings"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// postStore is the slice of jobqueue.Store the post routes use.
type postStore interface {
	PosterPostStatuses(ctx context.Context, posterProfileID string, jobIDs []string) ([]jobqueue.PostStatus, error)
}

type postRoutes struct {
	store postStore
}

// registerPostRoutes wires the poster's status view. Without an
// authenticator it answers 503 (as the flag route does).
func registerPostRoutes(ctx context.Context, mux *http.ServeMux, store postStore, secMgr security.Manager) {
	var authenticator security.Authenticator
	if secMgr != nil {
		authenticator = secMgr.GetAuthenticator(ctx)
	}
	p := &postRoutes{store: store}
	mux.Handle("GET /posts/status", signedInRoute(authenticator, http.HandlerFunc(p.handleStatus)))
	util.Log(ctx).Info("posts: GET /posts/status registered")
}

// signedInRoute requires a verified JWT; responses are never cached.
func signedInRoute(authenticator security.Authenticator, next http.Handler) http.Handler {
	var h http.Handler
	if authenticator == nil {
		h = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "auth_unavailable", "authentication is not configured")
		})
	} else {
		h = httpmw.NewCandidateAuth(authenticator)(next)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func (p *postRoutes) handleStatus(w http.ResponseWriter, r *http.Request) {
	profileID := httpmw.ProfileIDFromContext(r.Context())
	var ids []string
	for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) > jobqueue.MaxPostStatusIDs {
		writeError(w, http.StatusBadRequest, "too_many_ids", "at most 50 ids per request")
		return
	}
	posts, err := p.store.PosterPostStatuses(r.Context(), profileID, ids)
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("posts: status read failed")
		writeError(w, http.StatusInternalServerError, "status_failed", "could not load your posts")
		return
	}
	if posts == nil {
		posts = []jobqueue.PostStatus{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"posts": posts})
}
