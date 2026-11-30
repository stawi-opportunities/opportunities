package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// adminAudit receives every admin change (set by registerSourcesAdmin once
// the crawl database is open; nil logs only).
var adminAudit adminaudit.Recorder

// adminTxDB is the crawl database (TxAware) the transactional admin routes
// run in (set by registerSourcesAdmin; nil runs handlers without one, in
// tests).
var adminTxDB func(ctx context.Context, readOnly bool) *gorm.DB

// auditLister is the audit repository surface the audit page reads.
type auditLister interface {
	List(ctx context.Context, f adminaudit.Filter) ([]adminaudit.Entry, error)
}

// auditTx is the state of one transactional admin request.
type auditTx struct {
	recorded    bool
	err         error
	afterCommit []func(ctx context.Context)
}

type auditTxKey struct{}

func auditTxFrom(ctx context.Context) *auditTx {
	t, _ := ctx.Value(auditTxKey{}).(*auditTx)
	return t
}

// afterCommit runs fn once the request's change has committed (immediately
// outside a transactional route). Events that make another service read the
// changed row (the crawler re-syncing a source's schedule) must not fire
// before the row is visible.
func afterCommit(ctx context.Context, fn func(ctx context.Context)) {
	if t := auditTxFrom(ctx); t != nil {
		t.afterCommit = append(t.afterCommit, fn)
		return
	}
	fn(ctx)
}

// errNotAudited and errHandlerFailed end a transactional admin request
// without committing.
var (
	errNotAudited    = errors.New("admin audit: the change recorded no audit entry")
	errHandlerFailed = errors.New("admin: handler failed")
)

// requireAdminTx gates h like requireAdmin and runs it in one crawl-database
// transaction with its audit row: the change and its record commit together
// or not at all. The response is buffered and sent after the commit. A
// handler that answers 2xx without recording an audit entry is rolled back
// (every change through these routes is audited). Use it for routes whose
// change lives only in the crawl database.
func requireAdminTx(h http.HandlerFunc) http.HandlerFunc {
	return requireAdmin(func(w http.ResponseWriter, r *http.Request) { runInAuditTx(w, r, h) })
}

// runInAuditTx runs h (the write part of an admitted request) in one
// crawl-database transaction with its audit row; see requireAdminTx. A
// handler with slow network work (source verification) does that work
// first and runs only its write here, so no transaction is held open
// across the network.
func runInAuditTx(w http.ResponseWriter, r *http.Request, h http.HandlerFunc) {
	{
		if adminTxDB == nil {
			h(w, r)
			return
		}
		st := &auditTx{}
		buf := newBufferedResponse()
		err := adminTxDB(r.Context(), false).WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
			ctx := repository.WithTx(context.WithValue(r.Context(), auditTxKey{}, st), tx)
			h(buf, r.WithContext(ctx))
			switch {
			case buf.status >= http.StatusBadRequest:
				return errHandlerFailed
			case st.err != nil:
				return st.err
			case !st.recorded:
				return errNotAudited
			}
			return nil
		})
		switch {
		case err == nil:
			buf.flushTo(w)
			for _, fn := range st.afterCommit {
				fn(r.Context())
			}
		case errors.Is(err, errHandlerFailed):
			buf.flushTo(w)
		default:
			util.Log(r.Context()).WithError(err).Error("admin: change rolled back; its audit entry could not be written")
			writeError(w, http.StatusServiceUnavailable, "audit_failed", "the change was not applied because its audit record could not be written; retry")
		}
	}
}

// noChange marks a transactional admin request that answered successfully
// without changing anything (an idempotent no-op), so it needs no audit row.
func noChange(r *http.Request) {
	if t := auditTxFrom(r.Context()); t != nil {
		t.recorded = true
	}
}

// recordAudit records an admin change. On a transactional route the entry
// is written in the change's transaction and a failure rolls the change
// back. Elsewhere it is written on the request context and a failure is
// logged (cross-store changes use beginAudit instead).
func recordAudit(r *http.Request, rec adminaudit.Recorder, action, resourceType, resourceID string, before, after any) {
	log := util.Log(r.Context()).WithField("action", action).WithField("resource_type", resourceType).
		WithField("resource_id", resourceID).WithField("operator_id", adminActor(r))
	log.Info("admin action")
	st := auditTxFrom(r.Context())
	if rec == nil {
		if st != nil {
			st.err = errors.New("admin audit: no audit log configured")
		}
		return
	}
	err := rec.Record(r.Context(), adminaudit.Change{
		ActorID: adminActor(r), Action: action, ResourceType: resourceType, ResourceID: resourceID,
		Before: before, After: after, Reason: adminReason(r),
	})
	switch {
	case st != nil && err != nil:
		st.err = fmt.Errorf("record %s: %w", action, err)
	case st != nil:
		st.recorded = true
	case err != nil:
		log.WithError(err).Error("admin audit: write failed")
	}
}

// beginAudit records the intent of a change applied outside the crawl
// database (the catalog, R2 definitions, matching) before it is attempted.
// When the intent cannot be written the change is refused (503, ok false).
// The returned finish records the outcome, best effort.
func beginAudit(w http.ResponseWriter, r *http.Request, action, resourceType, resourceID string, before, planned any) (finish func(after any), ok bool) {
	actor, reason := adminActor(r), adminReason(r)
	if adminAudit == nil {
		writeError(w, http.StatusServiceUnavailable, "audit_unavailable", "the change was not attempted because there is no audit log")
		return nil, false
	}
	{
		if err := adminAudit.Record(r.Context(), adminaudit.Change{
			ActorID: actor, Action: action, ResourceType: resourceType, ResourceID: resourceID,
			Before: before, After: planned, Reason: reason, Phase: adminaudit.PhaseIntent,
		}); err != nil {
			util.Log(r.Context()).WithError(err).WithField("action", action).Error("admin audit: intent not recorded; change refused")
			writeError(w, http.StatusServiceUnavailable, "audit_unavailable", "the change was not attempted because its audit record could not be written; retry")
			return nil, false
		}
	}
	return func(after any) {
		util.Log(r.Context()).WithField("action", action).WithField("resource_type", resourceType).
			WithField("resource_id", resourceID).WithField("operator_id", actor).Info("admin action")
		if adminAudit == nil {
			return
		}
		if err := adminAudit.Record(r.Context(), adminaudit.Change{
			ActorID: actor, Action: action, ResourceType: resourceType, ResourceID: resourceID,
			After: after, Reason: reason, Phase: adminaudit.PhaseOutcome,
		}); err != nil {
			util.Log(r.Context()).WithError(err).WithField("action", action).
				Error("admin audit: outcome not recorded (the intent row records the attempt)")
		}
	}, true
}

// bufferedResponse holds a handler's response until its transaction
// commits.
type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedResponse() *bufferedResponse { return &bufferedResponse{header: http.Header{}} }

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

func (b *bufferedResponse) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *bufferedResponse) flushTo(w http.ResponseWriter) {
	for k, v := range b.header {
		w.Header()[k] = v
	}
	status := b.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(b.body.Bytes())
}

// sourceAuditView is the part of a source the audit log keeps: what an
// operator can change, not the system-maintained counters.
type sourceAuditView struct {
	Type                      domain.SourceType   `json:"type"`
	Name                      string              `json:"name"`
	BaseURL                   string              `json:"base_url"`
	Country                   string              `json:"country"`
	Language                  string              `json:"language"`
	Status                    domain.SourceStatus `json:"status"`
	Priority                  domain.Priority     `json:"priority"`
	CrawlIntervalSec          int                 `json:"crawl_interval_sec"`
	Kinds                     []string            `json:"kinds"`
	ListingPath               string              `json:"listing_path"`
	AutoApprove               bool                `json:"auto_approve"`
	FrontierEnabled           bool                `json:"frontier_enabled"`
	ExtractionPromptExtension string              `json:"extraction_prompt_extension,omitempty"`
	RequiredAttributesByKind  map[string][]string `json:"required_attributes_by_kind,omitempty"`
	RejectionReason           string              `json:"rejection_reason,omitempty"`
}

// sourceSnapshot returns the audit view of s (nil for nil).
func sourceSnapshot(s *domain.Source) any {
	if s == nil {
		return nil
	}
	return sourceAuditView{
		Type: s.Type, Name: s.Name, BaseURL: s.BaseURL, Country: s.Country, Language: s.Language,
		Status: s.Status, Priority: s.Priority, CrawlIntervalSec: s.CrawlIntervalSec,
		Kinds: s.Kinds, ListingPath: s.ListingPath, AutoApprove: s.AutoApprove,
		FrontierEnabled: s.FrontierEnabled, ExtractionPromptExtension: s.ExtractionPromptExtension,
		RequiredAttributesByKind: s.RequiredAttributesByKind, RejectionReason: s.RejectionReason,
	}
}

type auditAdmin struct{ repo auditLister }

func registerAuditAdmin(mux *http.ServeMux, repo auditLister) {
	a := &auditAdmin{repo: repo}
	mux.HandleFunc("GET /admin/audit", requireAdmin(a.handleList))
}

// handleList is GET /admin/audit?resource_type=&resource_id=&actor=&action=&before=<RFC3339>&before_id=&limit=.
// Entries come newest first; pass next_before and next_before_id for the
// next page (entries sharing a timestamp are not skipped).
func (a *auditAdmin) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := adminaudit.Filter{
		ResourceType: q.Get("resource_type"), ResourceID: q.Get("resource_id"),
		ActorID: q.Get("actor"), Action: q.Get("action"), BeforeID: q.Get("before_id"),
	}
	if v := q.Get("before"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_before", "before must be an RFC 3339 time")
			return
		}
		f.Before = t
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive number")
			return
		}
		f.Limit = n
	}
	entries, err := a.repo.List(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", "could not read the audit log")
		util.Log(r.Context()).WithError(err).Error("admin audit: list failed")
		return
	}
	next, nextID := "", ""
	if len(entries) > 0 {
		last := entries[len(entries)-1]
		next, nextID = last.CreatedAt.UTC().Format(time.RFC3339Nano), last.ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "next_before": next, "next_before_id": nextID})
}
