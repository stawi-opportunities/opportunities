// apps/api/cmd/posts.go
//
// Free posts (households and small businesses) for signed-in users:
//
//	GET /opportunities/{slug}/contact — a post's contact number, for a seeker
//	GET /posts/status?ids=a,b,c       — the caller's own posts' catalog state
//
// Both require a verified JWT (httpmw.NewCandidateAuth) and are never
// cached (Cache-Control: no-store).
package main

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// postStore is the slice of jobqueue.Store the post routes use.
type postStore interface {
	RevealPostContact(ctx context.Context, req jobqueue.RevealRequest) (phone, method string, err error)
	PosterPostStatuses(ctx context.Context, posterProfileID string, jobIDs []string) ([]jobqueue.PostStatus, error)
}

type postRoutes struct {
	store         postStore
	revealsPerDay int
	// revealsPerNetworkDay caps reveals from one network (an IPv4 address
	// or IPv6 /64) across every account; 0 turns the cap off.
	revealsPerNetworkDay int
	// networkSecret keys the stored network hash (none: no network cap).
	networkSecret []byte
}

// registerPostRoutes wires the contact reveal and the poster's status view.
// Without an authenticator both routes answer 503 (as the flag route does).
func registerPostRoutes(ctx context.Context, mux *http.ServeMux, store postStore, secMgr security.Manager, revealsPerDay, revealsPerNetworkDay int, networkSecret string) {
	var authenticator security.Authenticator
	if secMgr != nil {
		authenticator = secMgr.GetAuthenticator(ctx)
	}
	p := &postRoutes{store: store, revealsPerDay: revealsPerDay, revealsPerNetworkDay: revealsPerNetworkDay, networkSecret: []byte(networkSecret)}
	if networkSecret == "" && revealsPerNetworkDay > 0 {
		util.Log(ctx).Warn("posts: POSTS_REVEAL_NETWORK_SECRET unset; the per-network contact reveal cap is off")
	}
	mux.Handle("GET /opportunities/{slug}/contact", signedInRoute(authenticator, http.HandlerFunc(p.handleContact)))
	mux.Handle("GET /posts/status", signedInRoute(authenticator, http.HandlerFunc(p.handleStatus)))
	util.Log(ctx).WithField("reveals_per_day", revealsPerDay).
		Info("posts: GET /opportunities/{slug}/contact and GET /posts/status registered")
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

type postContactResponse struct {
	Phone       string `json:"phone"`
	Method      string `json:"method"`
	WhatsAppURL string `json:"whatsapp_url,omitempty"`
	TelURL      string `json:"tel_url,omitempty"`
}

func (p *postRoutes) handleContact(w http.ResponseWriter, r *http.Request) {
	profileID := httpmw.ProfileIDFromContext(r.Context())
	slug := strings.TrimSpace(r.PathValue("slug"))
	phone, method, err := p.store.RevealPostContact(r.Context(), jobqueue.RevealRequest{
		ProfileID: profileID, Slug: slug, NetworkKey: jobqueue.NetworkKeyOf(p.networkSecret, clientIP(r)),
		PerProfileDay: p.revealsPerDay, PerNetworkDay: p.revealsPerNetworkDay,
	})
	switch {
	case errors.Is(err, jobqueue.ErrContactNotAvailable):
		writeError(w, http.StatusNotFound, "not_available", "this listing has no contact number to show")
		return
	case errors.Is(err, jobqueue.ErrContactRevealNetworkLimit):
		util.Log(r.Context()).WithField("slug", slug).Warn("posts: network contact reveal cap reached")
		writeError(w, http.StatusTooManyRequests, "reveal_limit", "too many contact numbers were seen from this network today; try again tomorrow")
		return
	case errors.Is(err, jobqueue.ErrContactRevealLimit):
		writeError(w, http.StatusTooManyRequests, "reveal_limit", "you have seen the most contact numbers allowed today; try again tomorrow")
		return
	case err != nil:
		util.Log(r.Context()).WithError(err).WithField("slug", slug).Error("posts: contact reveal failed")
		writeError(w, http.StatusInternalServerError, "reveal_failed", "could not load the contact number")
		return
	}
	util.Log(r.Context()).WithField("slug", slug).WithField("profile_id", profileID).Info("posts: contact revealed")
	out := postContactResponse{Phone: phone, Method: method}
	digits := strings.TrimPrefix(phone, "+")
	if method == eventsv1.PostContactWhatsApp || method == eventsv1.PostContactBoth {
		out.WhatsAppURL = "https://wa.me/" + digits
	}
	if method == eventsv1.PostContactCall || method == eventsv1.PostContactBoth {
		out.TelURL = "tel:" + phone
	}
	writeJSON(w, http.StatusOK, out)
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
