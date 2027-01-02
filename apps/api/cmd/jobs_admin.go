// apps/api/cmd/jobs_admin.go
//
// Admin surface for browsing and sanitizing crawled opportunities.
// Public reads remain on /api/jobs/* (active, non-hidden only). Operators
// use this surface to:
//
//	GET    /admin/opportunities[?q=&kind=&country=&source_id=&hidden=&held=&limit=&offset=]
//	GET    /admin/opportunities/{slug}
//	PATCH  /admin/opportunities/{slug}   — clear fields / attribute keys / set values
//	DELETE /admin/opportunities/{slug}   — soft-hide (hidden=true)
//	POST   /admin/opportunities/{slug}/unhide
//	GET    /admin/ops/overview           — crawl pipeline at-a-glance
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

type jobsAdmin struct {
	// db is the product/catalog database (opportunities, opportunity_sources).
	db func(ctx context.Context, readOnly bool) *gorm.DB
	// crawlDB is the crawl database (sources, job_ingest_queue,
	// job_ingest_events, crawl_jobs, crawl_runs). Same pool as db when the
	// deployment keeps both planes in one database.
	crawlDB func(ctx context.Context, readOnly bool) *gorm.DB
}

func registerJobsAdmin(mux *http.ServeMux, db, crawlDB func(ctx context.Context, readOnly bool) *gorm.DB) {
	if crawlDB == nil {
		crawlDB = db
	}
	a := &jobsAdmin{db: db, crawlDB: crawlDB}
	mux.HandleFunc("GET /admin/ops/overview", requireAdmin(a.handleOpsOverview))
	// Moderators (requireModerator) list, read, release and reject posts
	// held for review, nothing else; owners and admins keep every route.
	mux.HandleFunc("GET /admin/opportunities", adminOrModerator(a.handleList, a.handleHeldList))
	mux.HandleFunc("GET /admin/opportunities/{slug}", adminOrModerator(a.handleGet, a.handleHeldGet))
	mux.HandleFunc("PATCH /admin/opportunities/{slug}", requireAdmin(a.handlePatch))
	mux.HandleFunc("DELETE /admin/opportunities/{slug}", adminOrModerator(a.handleDelete, heldOnly(a.handleDelete)))
	mux.HandleFunc("POST /admin/opportunities/{slug}/unhide", adminOrModerator(a.handleUnhide, heldOnly(a.handleUnhide)))
}

// errNotHeld: a moderator asked to change a listing that is not held for
// review.
var errNotHeld = errors.New("only posts held for review can be released or rejected by a moderator")

type heldOnlyKey struct{}

// heldOnly marks a release or rejection that may only end a hold (a
// moderator's): the change is refused, in its transaction, unless the
// listing was held when it was read.
func heldOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h(w, r.WithContext(context.WithValue(r.Context(), heldOnlyKey{}, true)))
	}
}

// errAlreadyDecided: a moderator repeated the decision that ended the hold
// (a double click, a retry after a lost response). The transaction rolls
// back and the request answers 200 with the post's current state.
var errAlreadyDecided = errors.New("the post is already in the state asked for")

func checkHeldOnly(ctx context.Context, ch jobqueue.VisibilityChange) error {
	if only, _ := ctx.Value(heldOnlyKey{}).(bool); only && !ch.WasHeld() {
		if !ch.Changed {
			return errAlreadyDecided
		}
		return errNotHeld
	}
	return nil
}

// handleHeldList is a moderator's list: the held posts only, whatever the
// query asks for.
func (a *jobsAdmin) handleHeldList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	q.Del("hidden")
	q.Set("held", "true")
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = q.Encode()
	a.handleList(w, r2)
}

// handleHeldGet is a moderator's read of one listing: held posts only.
func (a *jobsAdmin) handleHeldGet(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	row, err := a.loadBySlug(r.Context(), slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if row == nil {
		writeError(w, http.StatusNotFound, "not_found", "opportunity not found")
		return
	}
	if !jobqueue.IsHeld(row.Hidden, row.HiddenReason) {
		writeError(w, http.StatusForbidden, "forbidden", errNotHeld.Error())
		return
	}
	writeJSON(w, http.StatusOK, toAdminOpportunity(row))
}

// adminOpportunity is the wire shape for operator review (includes hidden).
type adminOpportunity struct {
	CanonicalID    string         `json:"canonical_id"`
	Slug           string         `json:"slug"`
	Kind           string         `json:"kind"`
	SourceID       string         `json:"source_id,omitempty"`
	Title          string         `json:"title"`
	Description    string         `json:"description,omitempty"`
	HowToApply     string         `json:"how_to_apply,omitempty"`
	IssuingEntity  string         `json:"issuing_entity,omitempty"`
	Country        string         `json:"country,omitempty"`
	Region         string         `json:"region,omitempty"`
	City           string         `json:"city,omitempty"`
	Remote         bool           `json:"remote"`
	ApplyURL       string         `json:"apply_url"`
	PostedAt       *time.Time     `json:"posted_at,omitempty"`
	Deadline       *time.Time     `json:"deadline,omitempty"`
	Currency       string         `json:"currency,omitempty"`
	AmountMin      float64        `json:"amount_min,omitempty"`
	AmountMax      float64        `json:"amount_max,omitempty"`
	EmploymentType string         `json:"employment_type,omitempty"`
	Seniority      string         `json:"seniority,omitempty"`
	GeoScope       string         `json:"geo_scope,omitempty"`
	Status         string         `json:"status"`
	Hidden         bool           `json:"hidden"`
	HiddenReason   string         `json:"hidden_reason,omitempty"`
	FirstSeenAt    time.Time      `json:"first_seen_at"`
	LastSeenAt     time.Time      `json:"last_seen_at"`
	Attributes     map[string]any `json:"attributes,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at"`
	// IsPost marks a free post by a household or small business
	// (attributes.apply_channel = stawi_post), so review can label it.
	IsPost bool `json:"is_post"`
}

func (a *jobsAdmin) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	where := []string{"1=1"}
	args := []any{}
	if v := strings.TrimSpace(q.Get("kind")); v != "" {
		args = append(args, v)
		where = append(where, "kind = ?")
	}
	if v := strings.ToUpper(strings.TrimSpace(q.Get("country"))); v != "" {
		args = append(args, v)
		where = append(where, "country = ?")
	}
	if v := strings.TrimSpace(q.Get("source_id")); v != "" {
		args = append(args, v)
		where = append(where, "source_id = ?")
	}
	switch strings.ToLower(strings.TrimSpace(q.Get("hidden"))) {
	case "true", "1", "yes":
		where = append(where, "hidden = true")
	case "false", "0", "no":
		where = append(where, "hidden = false")
	}
	// held=true: listings waiting for review (suspected scam, discriminatory
	// ad, new poster).
	switch strings.ToLower(strings.TrimSpace(q.Get("held"))) {
	case "true", "1", "yes":
		where = append(where, "hidden = true AND hidden_reason LIKE 'held:%'")
	case "false", "0", "no":
		where = append(where, "NOT (hidden = true AND COALESCE(hidden_reason, '') LIKE 'held:%')")
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		like := "%" + v + "%"
		args = append(args, like, like, like)
		where = append(where, "(title ILIKE ? OR issuing_entity ILIKE ? OR slug ILIKE ?)")
	}

	pred := strings.Join(where, " AND ")
	var total int64
	if err := a.db(r.Context(), true).Raw(
		`SELECT count(*) FROM opportunities WHERE `+pred, args...,
	).Scan(&total).Error; err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}

	listArgs := append(append([]any{}, args...), limit, offset)
	var rows []jobqueue.OpportunityRecord
	if err := a.db(r.Context(), true).Raw(
		`SELECT canonical_id, slug, kind, source_id, title, description, how_to_apply, issuing_entity,
		        country, region, city, remote, apply_url, posted_at, deadline, currency,
		        amount_min, amount_max, employment_type, seniority, geo_scope, status,
		        first_seen_at, last_seen_at, attributes, hidden, hidden_reason,
		        created_at, updated_at
		   FROM opportunities
		  WHERE `+pred+`
		  ORDER BY last_seen_at DESC
		  LIMIT ? OFFSET ?`, listArgs...,
	).Scan(&rows).Error; err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}

	out := make([]adminOpportunity, 0, len(rows))
	for i := range rows {
		out = append(out, toAdminOpportunity(&rows[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"opportunities": out,
		"total":         total,
		"limit":         limit,
		"offset":        offset,
	})
}

func (a *jobsAdmin) handleGet(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if slug == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "slug required")
		return
	}
	row, err := a.loadBySlug(r.Context(), slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if row == nil {
		writeError(w, http.StatusNotFound, "not_found", "opportunity not found")
		return
	}
	writeJSON(w, http.StatusOK, toAdminOpportunity(row))
}

// opportunityPatch is the body for PATCH /admin/opportunities/{slug}.
//
// ClearFields zero-or-nulls scalar columns (description, issuing_entity,
// region, city, currency, amount_min, amount_max, employment_type,
// seniority, geo_scope, deadline). ClearAttributes removes keys from the
// attributes jsonb bag. SetAttributes merges (or overwrites) keys.
// Title / ApplyURL / Kind when non-empty replace the stored value.
// Hide when non-nil forces hidden state (with optional HiddenReason).
type opportunityPatch struct {
	Title           *string        `json:"title,omitempty"`
	Description     *string        `json:"description,omitempty"`
	IssuingEntity   *string        `json:"issuing_entity,omitempty"`
	ApplyURL        *string        `json:"apply_url,omitempty"`
	Country         *string        `json:"country,omitempty"`
	Region          *string        `json:"region,omitempty"`
	City            *string        `json:"city,omitempty"`
	Currency        *string        `json:"currency,omitempty"`
	EmploymentType  *string        `json:"employment_type,omitempty"`
	Seniority       *string        `json:"seniority,omitempty"`
	GeoScope        *string        `json:"geo_scope,omitempty"`
	ClearFields     []string       `json:"clear_fields,omitempty"`
	ClearAttributes []string       `json:"clear_attributes,omitempty"`
	SetAttributes   map[string]any `json:"set_attributes,omitempty"`
	Hide            *bool          `json:"hide,omitempty"`
	HiddenReason    *string        `json:"hidden_reason,omitempty"`
}

var clearableFields = map[string]string{
	"description":     "description = NULL",
	"issuing_entity":  "issuing_entity = NULL",
	"region":          "region = NULL",
	"city":            "city = NULL",
	"currency":        "currency = NULL",
	"amount_min":      "amount_min = NULL",
	"amount_max":      "amount_max = NULL",
	"employment_type": "employment_type = NULL",
	"seniority":       "seniority = NULL",
	"geo_scope":       "geo_scope = NULL",
	"deadline":        "deadline = NULL",
	"posted_at":       "posted_at = NULL",
}

func (a *jobsAdmin) handlePatch(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if slug == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "slug required")
		return
	}
	var req opportunityPatch
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}

	row, err := a.loadBySlug(r.Context(), slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if row == nil {
		writeError(w, http.StatusNotFound, "not_found", "opportunity not found")
		return
	}

	sets := []string{"updated_at = now()"}
	args := []any{}

	setStr := func(col string, p *string) {
		if p == nil {
			return
		}
		v := strings.TrimSpace(*p)
		if v == "" {
			return
		}
		sets = append(sets, col+" = ?")
		args = append(args, v)
	}
	setStr("title", req.Title)
	setStr("description", req.Description)
	setStr("issuing_entity", req.IssuingEntity)
	setStr("country", req.Country)
	setStr("region", req.Region)
	setStr("city", req.City)
	setStr("currency", req.Currency)
	setStr("employment_type", req.EmploymentType)
	setStr("seniority", req.Seniority)
	setStr("geo_scope", req.GeoScope)
	if req.ApplyURL != nil {
		v := strings.TrimSpace(*req.ApplyURL)
		if v == "" {
			writeError(w, http.StatusBadRequest, "invalid_apply_url", "apply_url cannot be empty")
			return
		}
		sets = append(sets, "apply_url = ?")
		args = append(args, v)
	}
	for _, f := range req.ClearFields {
		sqlFrag, ok := clearableFields[strings.ToLower(strings.TrimSpace(f))]
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_clear_field",
				"unknown clear_fields entry: "+f)
			return
		}
		sets = append(sets, sqlFrag)
	}

	// Attribute bag mutations (merge then persist as a whole).
	attrs := map[string]any{}
	if len(row.Attributes) > 0 {
		_ = json.Unmarshal(row.Attributes, &attrs)
	}
	attrsChanged := false
	for _, k := range req.ClearAttributes {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		delete(attrs, k)
		attrsChanged = true
	}
	for k, v := range req.SetAttributes {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if v == nil {
			delete(attrs, k)
		} else {
			attrs[k] = v
		}
		attrsChanged = true
	}
	if attrsChanged {
		b, merr := json.Marshal(attrs)
		if merr != nil {
			writeError(w, http.StatusBadRequest, "bad_attributes", merr.Error())
			return
		}
		sets = append(sets, "attributes = ?::jsonb")
		args = append(args, string(b))
	}

	if req.Hide != nil {
		if *req.Hide {
			reason := "operator_sanitize"
			if req.HiddenReason != nil && strings.TrimSpace(*req.HiddenReason) != "" {
				reason = strings.TrimSpace(*req.HiddenReason)
			}
			sets = append(sets, "hidden = true", "hidden_reason = ?")
			args = append(args, reason)
		} else {
			sets = append(sets, "hidden = false", "hidden_reason = NULL")
		}
	}

	if len(sets) == 1 {
		// only updated_at — nothing to do
		writeJSON(w, http.StatusOK, toAdminOpportunity(row))
		return
	}

	finish, ok := beginAudit(w, r, "opportunity.patch", "opportunity", slug, toAdminOpportunity(row), req)
	if !ok {
		return
	}
	args = append(args, slug)
	sql := `UPDATE opportunities SET ` + strings.Join(sets, ", ") + ` WHERE slug = ?`
	var affected int64
	err = a.db(r.Context(), false).WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(sql, args...)
		if res.Error != nil {
			return res.Error
		}
		affected = res.RowsAffected
		if affected != 1 || req.Hide == nil || *req.Hide {
			return nil
		}
		// Releasing a listing approves it, as the unhide does.
		return jobqueue.MarkEmployerListingApprovedDB(r.Context(), tx, row.CanonicalID)
	})
	switch {
	case isSmokeSourceVisible(err):
		writeError(w, http.StatusConflict, "smoke_source_hidden", "a listing from the smoke-test source cannot be made visible")
		return
	case errors.Is(err, jobqueue.ErrEmployerListingUnlisted):
		writeError(w, http.StatusConflict, "employer_unlisted", "the employer has taken this listing down; it cannot be made visible")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "update_failed", err.Error())
		return
	case affected != 1:
		writeError(w, http.StatusNotFound, "not_found", "opportunity not found")
		return
	}

	updated, err := a.loadBySlug(r.Context(), slug)
	if err != nil || updated == nil {
		finish(map[string]any{"ok": true})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "slug": slug})
		return
	}
	finish(toAdminOpportunity(updated))
	writeJSON(w, http.StatusOK, toAdminOpportunity(updated))
}

func (a *jobsAdmin) handleDelete(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if slug == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "slug required")
		return
	}
	// A rejection reason is shown to the poster: bounded like any user text.
	reason := postreview.ClampReason(r.URL.Query().Get("reason"))
	if reason == "" {
		reason = "operator_removed"
	}
	finish, ok := beginAudit(w, r, "opportunity.hide", "opportunity", slug, nil, map[string]any{"hidden": true, "reason": reason})
	if !ok {
		return
	}
	// The hide and, for a held free post (a moderator's "Reject"), the
	// poster's notice commit together.
	var ch jobqueue.VisibilityChange
	err := a.db(r.Context(), false).WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		ch, err = jobqueue.SetListingVisibilityDB(r.Context(), tx, slug, true, reason)
		if err != nil {
			return err
		}
		if err := checkHeldOnly(r.Context(), ch); err != nil {
			return err
		}
		return jobqueue.NotifyPosterDB(r.Context(), tx, ch)
	})
	switch {
	case errors.Is(err, jobqueue.ErrListingNotFound):
		writeError(w, http.StatusNotFound, "not_found", "opportunity not found")
		return
	case errors.Is(err, jobqueue.ErrListingChanged):
		writeListingChanged(w)
		return
	case errors.Is(err, errNotHeld):
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	case errors.Is(err, errAlreadyDecided):
		state := map[string]any{"hidden": ch.PriorHidden, "reason": ch.PriorReason, "unchanged": true}
		finish(state)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "slug": slug, "hidden": ch.PriorHidden, "reason": ch.PriorReason})
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "delete_failed", err.Error())
		return
	}
	finish(map[string]any{"hidden": true, "reason": reason})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "slug": slug, "hidden": true, "reason": reason})
}

func (a *jobsAdmin) handleUnhide(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if slug == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "slug required")
		return
	}
	finish, ok := beginAudit(w, r, "opportunity.unhide", "opportunity", slug, nil, map[string]any{"hidden": false})
	if !ok {
		return
	}
	// The release, for an employer listing its approval stamp (which also
	// queues its embed), and for a held free post the poster's notice
	// commit together.
	var ch jobqueue.VisibilityChange
	err := a.db(r.Context(), false).WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		ch, err = jobqueue.SetListingVisibilityDB(r.Context(), tx, slug, false, "")
		if err != nil {
			return err
		}
		if err := checkHeldOnly(r.Context(), ch); err != nil {
			return err
		}
		if err := jobqueue.MarkEmployerListingApprovedDB(r.Context(), tx, ch.CanonicalID); err != nil {
			return err
		}
		return jobqueue.NotifyPosterDB(r.Context(), tx, ch)
	})
	switch {
	case isSmokeSourceVisible(err):
		writeError(w, http.StatusConflict, "smoke_source_hidden", "a listing from the smoke-test source cannot be made visible")
		return
	case errors.Is(err, jobqueue.ErrEmployerListingUnlisted):
		writeError(w, http.StatusConflict, "employer_unlisted", "the employer has taken this listing down; it cannot be made visible")
		return
	case errors.Is(err, jobqueue.ErrListingNotFound):
		writeError(w, http.StatusNotFound, "not_found", "opportunity not found")
		return
	case errors.Is(err, jobqueue.ErrListingChanged):
		writeListingChanged(w)
		return
	case errors.Is(err, errNotHeld):
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	case errors.Is(err, errAlreadyDecided):
		finish(map[string]any{"hidden": ch.PriorHidden, "unchanged": true})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "slug": slug, "hidden": ch.PriorHidden})
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "unhide_failed", err.Error())
		return
	}
	finish(map[string]any{"hidden": false})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "slug": slug, "hidden": false})
}

// writeListingChanged answers a release or rejection of a held post that
// another moderator decided first, differently.
func writeListingChanged(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "listing_changed", "this post was already reviewed; reload to see its current state")
}

func (a *jobsAdmin) handleOpsOverview(w http.ResponseWriter, r *http.Request) {
	type counts struct {
		ActiveJobs      int64 `json:"active_jobs"`
		HiddenJobs      int64 `json:"hidden_jobs"`
		SourcesActive   int64 `json:"sources_active"`
		SourcesPaused   int64 `json:"sources_paused"`
		SourcesTotal    int64 `json:"sources_total"`
		QueuePending    int64 `json:"queue_pending"`
		QueueProcessing int64 `json:"queue_processing"`
		QueueDead       int64 `json:"queue_dead"`
		Rejected24h     int64 `json:"rejected_24h"`
		Published24h    int64 `json:"published_24h"`
		CrawlJobs24h    int64 `json:"crawl_jobs_24h"`
		CrawlFailed24h  int64 `json:"crawl_failed_24h"`
		ActiveRuns      int64 `json:"active_runs"`
	}
	var c counts
	// Product plane: opportunities.
	if err := a.db(r.Context(), true).Raw(`
		SELECT
		  (SELECT count(*) FROM opportunities WHERE hidden = false AND status = 'active') AS active_jobs,
		  (SELECT count(*) FROM opportunities WHERE hidden = true) AS hidden_jobs
	`).Row().Scan(&c.ActiveJobs, &c.HiddenJobs); err != nil {
		writeError(w, http.StatusInternalServerError, "overview_failed", err.Error())
		return
	}
	// Crawl plane: sources, ingest queue/events, crawl jobs and runs.
	if err := a.crawlDB(r.Context(), true).Raw(`
		SELECT
		  (SELECT count(*) FROM sources WHERE status = 'active') AS sources_active,
		  (SELECT count(*) FROM sources WHERE status = 'paused') AS sources_paused,
		  (SELECT count(*) FROM sources) AS sources_total,
		  (SELECT count(*) FROM job_ingest_queue WHERE status IN ('pending','retry')) AS queue_pending,
		  (SELECT count(*) FROM job_ingest_queue WHERE status = 'processing') AS queue_processing,
		  (SELECT count(*) FROM job_ingest_queue WHERE status = 'dead') AS queue_dead,
		  (SELECT count(*) FROM job_ingest_events WHERE event_type = 'rejected' AND occurred_at >= now() - interval '24 hours') AS rejected_24h,
		  (SELECT count(*) FROM job_ingest_events WHERE event_type = 'processed' AND occurred_at >= now() - interval '24 hours') AS published_24h,
		  (SELECT count(*) FROM crawl_jobs WHERE scheduled_at >= now() - interval '24 hours') AS crawl_jobs_24h,
		  (SELECT count(*) FROM crawl_jobs WHERE scheduled_at >= now() - interval '24 hours' AND status = 'failed') AS crawl_failed_24h,
		  (SELECT count(*) FROM crawl_runs WHERE status IN ('running','paused')) AS active_runs
	`).Row().Scan(
		&c.SourcesActive, &c.SourcesPaused, &c.SourcesTotal,
		&c.QueuePending, &c.QueueProcessing, &c.QueueDead,
		&c.Rejected24h, &c.Published24h,
		&c.CrawlJobs24h, &c.CrawlFailed24h, &c.ActiveRuns,
	); err != nil {
		writeError(w, http.StatusInternalServerError, "overview_failed", err.Error())
		return
	}

	// Top rejection reasons (24h, global) from the crawl plane.
	reasons := map[string]int64{}
	rows, rerr := a.crawlDB(r.Context(), true).Raw(`
		SELECT COALESCE(NULLIF(reason, ''), 'unknown') AS reason, count(*)::bigint
		  FROM (
		    SELECT jsonb_array_elements_text(
		             CASE WHEN jsonb_typeof(details->'reasons') = 'array'
		                  THEN details->'reasons' ELSE '[]'::jsonb END
		           ) AS reason
		      FROM job_ingest_events
		     WHERE event_type = 'rejected' AND occurred_at >= now() - interval '24 hours'
		    UNION ALL
		    SELECT details->>'reason'
		      FROM job_ingest_events
		     WHERE event_type = 'rejected' AND occurred_at >= now() - interval '24 hours'
		       AND COALESCE(details->>'reason','') <> ''
		       AND (details->'reasons' IS NULL OR jsonb_typeof(details->'reasons') <> 'array'
		            OR jsonb_array_length(details->'reasons') = 0)
		  ) x
		 GROUP BY 1 ORDER BY 2 DESC LIMIT 20
	`).Rows()
	if rerr == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var reason string
			var n int64
			if rows.Scan(&reason, &n) == nil {
				reasons[reason] = n
			}
		}
	}

	// Recent opportunities for the ops dashboard feed.
	var recent []jobqueue.OpportunityRecord
	_ = a.db(r.Context(), true).Raw(`
		SELECT canonical_id, slug, kind, source_id, title, description, how_to_apply, issuing_entity,
		       country, region, city, remote, apply_url, posted_at, deadline, currency,
		       amount_min, amount_max, employment_type, seniority, geo_scope, status,
		       first_seen_at, last_seen_at, attributes, hidden, hidden_reason,
		       created_at, updated_at
		  FROM opportunities
		 ORDER BY last_seen_at DESC
		 LIMIT 15
	`).Scan(&recent).Error
	recentOut := make([]adminOpportunity, 0, len(recent))
	for i := range recent {
		recentOut = append(recentOut, toAdminOpportunity(&recent[i]))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"counts":            c,
		"rejection_reasons": reasons,
		"recent":            recentOut,
		"generated_at":      time.Now().UTC(),
	})
}

func (a *jobsAdmin) loadBySlug(ctx context.Context, slug string) (*jobqueue.OpportunityRecord, error) {
	var row jobqueue.OpportunityRecord
	err := a.db(ctx, true).Raw(`
		SELECT canonical_id, slug, kind, source_id, title, description, how_to_apply, issuing_entity,
		       country, region, city, remote, apply_url, posted_at, deadline, currency,
		       amount_min, amount_max, employment_type, seniority, geo_scope, status,
		       first_seen_at, last_seen_at, attributes, hidden, hidden_reason,
		       created_at, updated_at
		  FROM opportunities WHERE slug = ? LIMIT 1`, slug).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.Slug == "" {
		return nil, nil
	}
	return &row, nil
}

func toAdminOpportunity(r *jobqueue.OpportunityRecord) adminOpportunity {
	out := adminOpportunity{
		CanonicalID: r.CanonicalID,
		Slug:        r.Slug,
		Kind:        r.Kind,
		Title:       r.Title,
		Remote:      r.Remote,
		ApplyURL:    r.ApplyURL,
		Status:      r.Status,
		Hidden:      r.Hidden,
		FirstSeenAt: r.FirstSeenAt,
		LastSeenAt:  r.LastSeenAt,
		UpdatedAt:   r.UpdatedAt,
		PostedAt:    r.PostedAt,
		Deadline:    r.Deadline,
	}
	if r.SourceID != nil {
		out.SourceID = *r.SourceID
	}
	if r.Description != nil {
		out.Description = *r.Description
	}
	if r.HowToApply != nil {
		out.HowToApply = *r.HowToApply
	}
	if r.IssuingEntity != nil {
		out.IssuingEntity = *r.IssuingEntity
	}
	if r.Country != nil {
		out.Country = *r.Country
	}
	if r.Region != nil {
		out.Region = *r.Region
	}
	if r.City != nil {
		out.City = *r.City
	}
	if r.Currency != nil {
		out.Currency = *r.Currency
	}
	if r.AmountMin != nil {
		out.AmountMin = *r.AmountMin
	}
	if r.AmountMax != nil {
		out.AmountMax = *r.AmountMax
	}
	if r.EmploymentType != nil {
		out.EmploymentType = *r.EmploymentType
	}
	if r.Seniority != nil {
		out.Seniority = *r.Seniority
	}
	if r.GeoScope != nil {
		out.GeoScope = *r.GeoScope
	}
	if r.HiddenReason != nil {
		out.HiddenReason = *r.HiddenReason
	}
	if len(r.Attributes) > 0 {
		var attrs map[string]any
		if json.Unmarshal(r.Attributes, &attrs) == nil {
			out.Attributes = attrs
			out.IsPost = attrs["apply_channel"] == jobqueue.PostApplyChannel
		}
	}
	return out
}

// isSmokeSourceVisible reports whether err is the schema refusing to make a
// smoke-test listing visible (constraint opportunities_smoke_source_hidden).
func isSmokeSourceVisible(err error) bool {
	return err != nil && strings.Contains(err.Error(), "opportunities_smoke_source_hidden")
}
