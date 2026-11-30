package main

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// auditWriteTimeout bounds the audit insert after a committed change.
const auditWriteTimeout = 10 * time.Second

// adminAudit receives every admin change (set by registerSourcesAdmin once
// the crawl database is open; nil logs only).
var adminAudit adminaudit.Recorder

// auditLister is the audit repository surface the audit page reads.
type auditLister interface {
	List(ctx context.Context, f adminaudit.Filter) ([]adminaudit.Entry, error)
}

// recordAudit logs an admin change and writes it to the audit log. The
// change has already committed, so a failed audit write cannot undo it: it
// is logged at error level (alerting) instead. Settings changes do not come
// through here; they commit their audit row in the same transaction.
func recordAudit(r *http.Request, rec adminaudit.Recorder, action, resourceType, resourceID string, before, after any) {
	log := util.Log(r.Context()).WithField("action", action).WithField("resource_type", resourceType).
		WithField("resource_id", resourceID).WithField("operator_id", adminActor(r))
	log.Info("admin action")
	if rec == nil {
		return
	}
	// The change has already committed; its record must not be lost because
	// the operator's client went away mid-request. This is the one deliberate
	// exception to honouring request cancellation: it covers only this
	// insert, keeps the request's values (trace, logger) and is bounded by
	// auditWriteTimeout. Settings changes need no exception: their audit row
	// commits in the change's own transaction.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), auditWriteTimeout)
	defer cancel()
	if err := rec.Record(ctx, adminaudit.Change{
		ActorID: adminActor(r), Action: action, ResourceType: resourceType, ResourceID: resourceID,
		Before: before, After: after, Reason: adminReason(r),
	}); err != nil {
		log.WithError(err).Error("admin audit: write failed; the change is applied but not in the audit log")
	}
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
