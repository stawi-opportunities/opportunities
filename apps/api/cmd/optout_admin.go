package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
)

// optOutStore is the opt-out repository surface the admin routes use.
type optOutStore interface {
	List(ctx context.Context) ([]optout.Entry, error)
	Create(ctx context.Context, e *optout.Entry) error
	Delete(ctx context.Context, id string) (*optout.Entry, error)
}

// optOutSources is the source repository surface adding an opt-out uses.
type optOutSources interface {
	ListAll(ctx context.Context) ([]*domain.Source, error)
	StopSource(ctx context.Context, id, operator string, at time.Time) error
}

// optOutAdmin serves the owner-managed crawl opt-out list: a site that asks
// us to stop crawling it is added here, and is refused by every crawl-plane
// fetch from then on (docs/ops/crawl-framework.md, "Opt-out").
type optOutAdmin struct {
	store   optOutStore
	sources optOutSources
	// emitScheduling re-syncs a stopped source's crawl schedule (nil: not
	// wired).
	emitScheduling schedulingEmitFn
	// refreshed is called after a change commits, so this process's own
	// provider serves the new list at once (nil: none).
	refreshed func(ctx context.Context)
	now       func() time.Time
}

func registerOptOutAdmin(mux *http.ServeMux, a *optOutAdmin) {
	if a.now == nil {
		a.now = time.Now
	}
	mux.HandleFunc("GET /admin/opt-outs", requireAdmin(a.handleList))
	mux.HandleFunc("POST /admin/opt-outs", requireAdminTx(a.handleAdd))
	mux.HandleFunc("DELETE /admin/opt-outs/{id}", requireAdminTx(a.handleRemove))
}

func (a *optOutAdmin) handleList(w http.ResponseWriter, r *http.Request) {
	rows, err := a.store.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	if rows == nil {
		rows = []optout.Entry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows, "kinds": crawlpolicy.OptOutKinds})
}

// optOutRequest is the body of an add. Its top-level "reason" (who asked,
// and how) is the change reason the admin gate takes for the audit log
// (adminReason); the entry stores it too.
type optOutRequest struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	// RequestedAt is when the site asked (RFC 3339 or YYYY-MM-DD); empty
	// is now.
	RequestedAt string `json:"requested_at"`
}

func parseRequestedAt(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, errors.New("requested_at: want RFC 3339 or YYYY-MM-DD")
	}
	return t, nil
}

// handleAdd puts a site on the list and stops every source on it at once
// (status disabled, its crawl schedule archived); every crawl-plane process
// refuses the site's URLs within its provider's refresh interval.
func (a *optOutAdmin) handleAdd(w http.ResponseWriter, r *http.Request) {
	var req optOutRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	at, err := parseRequestedAt(req.RequestedAt)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_requested_at", err.Error())
		return
	}
	if !at.IsZero() && at.After(a.now().Add(24*time.Hour)) {
		writeError(w, http.StatusBadRequest, "invalid_requested_at", "requested_at is in the future")
		return
	}
	operator := adminActor(r)
	if operator == "" {
		operator = "anonymous"
	}
	e, err := optout.NewEntry(req.Kind, req.Value, adminReason(r), at, operator)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_opt_out", err.Error())
		return
	}
	ctx := r.Context()
	if err := a.store.Create(ctx, e); err != nil {
		if errors.Is(err, optout.ErrExists) {
			writeError(w, http.StatusConflict, "already_opted_out", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "create_failed", err.Error())
		return
	}
	stopped, err := a.stopSources(ctx, e, operator)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stop_sources_failed", err.Error())
		return
	}
	recordAudit(r, adminAudit, "opt_out.add", "opt_out", e.ID, nil,
		map[string]any{"entry": e, "stopped_sources": stopped})
	if a.refreshed != nil {
		afterCommit(ctx, a.refreshed)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"entry": e, "stopped_sources": stopped})
}

// stopSources stops every source whose base or listing URL the entry covers
// and that is not stopped already, and returns their ids.
func (a *optOutAdmin) stopSources(ctx context.Context, e *optout.Entry, operator string) ([]string, error) {
	all, err := a.sources.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	list := crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{e.Rule()})
	stopped := []string{}
	now := a.now().UTC()
	for _, s := range all {
		if s.Status == domain.SourceDisabled {
			continue
		}
		_, onBase := list.Match(s.BaseURL)
		_, onListing := list.Match(strings.TrimSuffix(s.BaseURL, "/") + "/" + strings.TrimPrefix(s.ListingPath, "/"))
		if !onBase && !onListing {
			continue
		}
		if err := a.sources.StopSource(ctx, s.ID, operator, now); err != nil {
			return nil, err
		}
		stopped = append(stopped, s.ID)
		if a.emitScheduling != nil {
			id := s.ID
			afterCommit(ctx, func(c context.Context) { a.emitScheduling(c, id) })
		}
	}
	if len(stopped) > 0 {
		util.Log(ctx).WithField("opt_out", e.Rule().String()).WithField("stopped_sources", len(stopped)).
			Info("crawl opt-out: sources on the site stopped")
	}
	return stopped, nil
}

// handleRemove takes a site off the list. Its stopped sources stay stopped:
// an operator starts each one again if the site allows it.
func (a *optOutAdmin) handleRemove(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(adminReason(r)) == "" {
		writeError(w, http.StatusBadRequest, "reason_required",
			"say why the site may be crawled again (?reason=): its permission, and when")
		return
	}
	e, err := a.store.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, optout.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "delete_failed", err.Error())
		return
	}
	recordAudit(r, adminAudit, "opt_out.remove", "opt_out", e.ID, e, nil)
	if a.refreshed != nil {
		afterCommit(r.Context(), a.refreshed)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": e.ID})
}
