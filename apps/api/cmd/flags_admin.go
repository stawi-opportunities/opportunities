// apps/api/cmd/flags_admin.go
//
// User-facing scam-flagging + operator triage. The public
// POST /opportunities/{slug}/flag is always served, rate limited per
// client IP, and requires a verified JWT; admin /admin/flags/* are wired
// only with the source-admin surface (SOURCE_ADMIN_ENABLED) and require
// the same Bearer-token check as the source-admin endpoints.
//
// Threshold rule: when an insert pushes the unresolved scam-flag count
// for a slug to >= domain.FlagAutoActionThreshold, the API hides the
// authoritative PostgreSQL row in the same request.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/scamguarantee"
)

// flagAdminRepo is the narrow slice of repository.FlagRepository the
// handlers use. Pulled into an interface so tests can swap an in-memory
// fake without standing up Postgres.
type flagAdminRepo interface {
	Create(ctx context.Context, f *domain.OpportunityFlag) error
	GetByID(ctx context.Context, id string) (*domain.OpportunityFlag, error)
	ExistsForUser(ctx context.Context, slug, submittedBy string) (bool, error)
	ListByOpportunity(ctx context.Context, slug string) ([]*domain.OpportunityFlag, error)
	ListUnresolved(ctx context.Context, reason domain.FlagReason, slug string, limit, offset int) ([]*domain.OpportunityFlag, error)
	CountUnresolvedByOpportunity(ctx context.Context, slug string) (int, error)
	Resolve(ctx context.Context, id, by string, action domain.FlagResolutionAction) error
	ResolveAllForOpportunity(ctx context.Context, slug, by string, action domain.FlagResolutionAction) (int64, error)
	TopFlagged(ctx context.Context, limit int) ([]repository.TopFlaggedRow, error)
}

// jobsLookup is the narrow slice of JobsBackend the flag admin uses
// to resolve a slug → opportunity row (kind discriminator) when
// annotating a freshly-submitted flag.
type jobsLookup interface {
	GetBySlug(ctx context.Context, slug string) (*job, error)
}

type opportunityHider interface {
	Hide(context.Context, string, string) error
}

// scamModeration is the classifier-backed moderation surface the flag
// handler uses: evaluate a flagged listing and hide it when confirmed, and
// record handling time when a moderator resolves a hide. *moderation.ScamService
// implements it; nil (unit tests without a database) keeps the legacy
// threshold-only path.
type scamModeration interface {
	Available() bool
	EvaluateAndAct(ctx context.Context, slug string) (moderation.ScamActionResult, error)
	RecordOperatorRemoval(ctx context.Context, slug, reason, actor string) (moderation.ScamActionResult, error)
}
type postgresOpportunityHider struct {
	db func(context.Context, bool) *gorm.DB
}

func (h postgresOpportunityHider) Hide(ctx context.Context, slug, reason string) error {
	result := h.db(ctx, false).WithContext(ctx).Exec(`UPDATE opportunities SET hidden=true, hidden_reason=?, updated_at=now() WHERE slug=?`, reason, slug)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// flagsAdmin bundles dependencies for both the public flag endpoint
// and the admin triage endpoints.
type flagsAdmin struct {
	repo       flagAdminRepo
	sourceRepo sourceAdminRepo // reused for ban_source action
	jobs       jobsLookup
	hider      opportunityHider
	scam       scamModeration
}

// registerFlagsAdmin wires the user-facing POST /opportunities/{slug}/flag
// endpoint on every api, and the /admin/flags/* + /admin/opportunities/*
// triage routes only when adminEnabled (SOURCE_ADMIN_ENABLED). db is the
// api's own datastore pool: flagging needs no second pool.
//
// The public route is rate limited per client IP (limiter, outermost so a
// flood is turned away before token verification or a database read) and
// requires a verified JWT, checked with secMgr (the main service's security
// manager; nil is allowed). When no authenticator is configured the route
// still exists and answers 503, so a broken issuer is visible
// instead of the report button silently 404ing.
func registerFlagsAdmin(
	ctx context.Context,
	mux *http.ServeMux,
	jm JobsBackend,
	db func(context.Context, bool) *gorm.DB,
	limiter *flagRateLimiter,
	secMgr security.Manager,
	adminEnabled bool,
) {
	log := util.Log(ctx)

	a := &flagsAdmin{
		repo:       repository.NewFlagRepository(db),
		sourceRepo: repository.NewSourceRepository(db),
		jobs:       jm,
		hider:      postgresOpportunityHider{db: db},
	}
	if db != nil && db(ctx, true) != nil {
		scamSvc := moderation.NewScamService(db)
		recorder := scamguarantee.NewService(db, nil, nil)
		scamSvc.OnScamConfirmed = func(hookCtx context.Context, slug string) error {
			_, err := recorder.RecordConfirmed(hookCtx, slug)
			return err
		}
		a.scam = scamSvc
	}

	// A verified JWT is required. The edge gateway does not verify tokens,
	// so the signature check must happen here, with the main service's
	// security manager (no second Frame service to build or stop).
	var authenticator security.Authenticator
	if secMgr != nil {
		authenticator = secMgr.GetAuthenticator(ctx)
	}
	if authenticator == nil {
		log.Error("flags: no OIDC authenticator configured; POST /opportunities/{slug}/flag will return 503")
	}
	mux.Handle("POST /opportunities/{slug}/flag",
		limiter.middleware(userFlagRoute(authenticator, http.HandlerFunc(a.handleUserFlag))))
	log.Info("flags: POST /opportunities/{slug}/flag registered")

	if !adminEnabled {
		return
	}
	// Admin endpoints — Bearer token enforced via requireAdmin.
	mux.HandleFunc("GET /admin/flags", requireAdmin(a.handleListUnresolved))
	mux.HandleFunc("GET /admin/flags/{id}", requireAdmin(a.handleGetFlag))
	mux.HandleFunc("POST /admin/flags/{id}/resolve", requireAdmin(a.handleResolve))
	mux.HandleFunc("GET /admin/opportunities/{slug}/flags", requireAdmin(a.handleListForOpportunity))
	mux.HandleFunc("GET /admin/opportunities/top-flagged", requireAdmin(a.handleTopFlagged))
	log.Info("flags admin: /admin/flags/* registered")
}

// maxFlagSlugLen is the opportunity_flags.opportunity_slug column width.
const maxFlagSlugLen = 255

// userFlagRequest is the body shape for POST /opportunities/{slug}/flag.
type userFlagRequest struct {
	Reason      domain.FlagReason `json:"reason"`
	Description string            `json:"description"`
}

// handleUserFlag is the public-facing flag endpoint. Auth is REQUIRED
// (anonymous flagging is disabled to prevent abuse). On a duplicate
// flag from the same user, returns 409. On the third+ unresolved scam
// flag for the slug, emits OpportunityAutoFlaggedV1 (best-effort).
func (a *flagsAdmin) handleUserFlag(w http.ResponseWriter, r *http.Request) {
	profileID := httpmw.ProfileIDFromContext(r.Context())
	slug := r.PathValue("slug")
	if slug == "" {
		writeError(w, http.StatusBadRequest, "missing_slug", "slug is required")
		return
	}

	var req userFlagRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if !domain.IsKnownFlagReason(req.Reason) {
		writeError(w, http.StatusBadRequest, "invalid_reason",
			fmt.Sprintf("reason must be one of: scam, expired, duplicate, spam, other (got %q)", req.Reason))
		return
	}
	if len(req.Description) > domain.FlagDescriptionMaxLen {
		writeError(w, http.StatusBadRequest, "description_too_long",
			fmt.Sprintf("description must be ≤ %d chars (got %d)",
				domain.FlagDescriptionMaxLen, len(req.Description)))
		return
	}

	if len(slug) > maxFlagSlugLen {
		writeError(w, http.StatusBadRequest, "invalid_slug", "slug is too long")
		return
	}

	// Only a listing the public can see can be reported: an unknown or
	// hidden slug answers 404 (as the detail page does), so the table only
	// ever holds flags against real listings. The row also gives the kind.
	kind := ""
	if a.jobs != nil {
		j, err := a.jobs.GetBySlug(r.Context(), slug)
		if err != nil {
			writeUpstreamError(r.Context(), w, "flag listing lookup", err)
			return
		}
		if j == nil || j.Visibility == visibilityHidden {
			writeError(w, http.StatusNotFound, "not_found", "opportunity not found")
			return
		}
		kind = j.Kind
	}

	// Fast-path 409, after the visibility check so a hidden slug never
	// answers differently for a profile that flagged it earlier.
	exists, err := a.repo.ExistsForUser(r.Context(), slug, profileID)
	if err != nil {
		util.Log(r.Context()).WithError(err).WithField("slug", slug).Error("flags: duplicate check failed")
		writeError(w, http.StatusInternalServerError, "lookup_failed", "could not record the report")
		return
	}
	if exists {
		writeError(w, http.StatusConflict, "already_flagged",
			"this profile has already flagged this opportunity")
		return
	}

	flag := &domain.OpportunityFlag{
		OpportunitySlug: slug,
		OpportunityKind: kind,
		SubmittedBy:     profileID,
		Reason:          req.Reason,
		Description:     req.Description,
	}
	if err := a.repo.Create(r.Context(), flag); err != nil {
		// Race condition guard: between ExistsForUser and Create another
		// concurrent request may have inserted. Treat the unique-index
		// violation as a 409 too.
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "already_flagged",
				"this profile has already flagged this opportunity (race)")
			return
		}
		util.Log(r.Context()).WithError(err).WithField("slug", slug).Error("flags: create failed")
		writeError(w, http.StatusInternalServerError, "create_failed", "could not record the report")
		return
	}

	util.Log(r.Context()).
		WithField("slug", slug).
		WithField("kind", kind).
		WithField("reason", string(req.Reason)).
		WithField("submitted_by", profileID).
		WithField("flag_id", flag.ID).
		Info("opportunity flag submitted")

	// Threshold check + auto-action emit. Done synchronously so the
	// response can carry the auto-action signal; the emit itself uses a
	// short-bounded context so a slow event bus can't add user-facing
	// latency.
	autoActioned := false
	if req.Reason == domain.FlagScam {
		count, err := a.repo.CountUnresolvedByOpportunity(r.Context(), slug)
		if err != nil {
			util.Log(r.Context()).WithError(err).
				WithField("slug", slug).
				Warn("flag threshold check failed")
		} else if a.scam != nil && a.scam.Available() {
			// The classifier combines the text signals, this report and
			// source reputation; it also applies the legacy three-flag
			// threshold. A classifier failure falls back to the threshold.
			res, serr := a.scam.EvaluateAndAct(r.Context(), slug)
			if serr != nil {
				util.Log(r.Context()).WithError(serr).WithField("slug", slug).
					Warn("flag scam classification failed")
				if count >= domain.FlagAutoActionThreshold {
					autoActioned = a.hideAutoFlag(r.Context(), slug, kind, count)
				}
			} else if res.Action == moderation.ScamActionRemoved {
				autoActioned = true
				log := util.Log(r.Context()).
					WithField("slug", slug).
					WithField("handled_by", res.HandledBy).
					WithField("score", res.Evaluation.Assessment.Score).
					WithField("hidden_reason", res.HiddenReason)
				if res.HandlingSeconds != nil {
					log = log.WithField("handling_seconds", *res.HandlingSeconds)
				}
				log.Info("opportunity scam classifier removed listing")
			}
		} else if count >= domain.FlagAutoActionThreshold {
			autoActioned = a.hideAutoFlag(r.Context(), slug, kind, count)
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":            flag.ID,
		"slug":          slug,
		"kind":          kind,
		"reason":        flag.Reason,
		"auto_actioned": autoActioned,
	})
}

// emitAutoFlag publishes OpportunityAutoFlaggedV1 (best-effort). Returns
// true if the emit succeeded — false on missing emitter or transport
// error. The structured-log line is unconditional so operators always
// see the threshold trip in OpenObserve regardless of the event-bus
// state.
func (a *flagsAdmin) hideAutoFlag(ctx context.Context, slug, kind string, count int) bool {
	log := util.Log(ctx).
		WithField("slug", slug).
		WithField("kind", kind).
		WithField("flag_count", count)
	log.Warn("opportunity auto-flagged: threshold tripped")

	if a.hider == nil {
		return false
	}
	if err := a.hider.Hide(ctx, slug, "scam flag threshold"); err != nil {
		log.WithError(err).Warn("opportunity auto-hide failed")
		return false
	}
	return true
}

// handleListUnresolved is GET /admin/flags. Filters: reason, slug,
// limit, offset.
func (a *flagsAdmin) handleListUnresolved(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	reason := domain.FlagReason(q.Get("reason"))
	slug := q.Get("slug")
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))

	if reason != "" && !domain.IsKnownFlagReason(reason) {
		writeError(w, http.StatusBadRequest, "invalid_reason",
			fmt.Sprintf("unknown reason %q", reason))
		return
	}

	flags, err := a.repo.ListUnresolved(r.Context(), reason, slug, limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"flags":  flags,
		"count":  len(flags),
		"limit":  limit,
		"offset": offset,
	})
}

// handleGetFlag is GET /admin/flags/{id}.
func (a *flagsAdmin) handleGetFlag(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	flag, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if flag == nil {
		writeError(w, http.StatusNotFound, "not_found", "flag not found")
		return
	}
	writeJSON(w, http.StatusOK, flag)
}

// handleListForOpportunity is GET /admin/opportunities/{slug}/flags —
// every flag (resolved or not) for one slug, for context when an
// operator is reviewing.
func (a *flagsAdmin) handleListForOpportunity(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	flags, err := a.repo.ListByOpportunity(r.Context(), slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"slug":  slug,
		"flags": flags,
		"count": len(flags),
	})
}

// resolveRequest is the body shape for POST /admin/flags/{id}/resolve.
//
// SourceID is optional and only consulted when Action == "ban_source".
type resolveRequest struct {
	Action   domain.FlagResolutionAction `json:"action"`
	Note     string                      `json:"note"`
	SourceID string                      `json:"source_id,omitempty"`
}

// handleResolve is POST /admin/flags/{id}/resolve. Action is one of
// "ignore", "hide", "ban_source". The ban_source action additionally
// stops the source the bad opportunity came from and bulk-resolves
// every flag pointing at any opportunity from that source.
func (a *flagsAdmin) handleResolve(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req resolveRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if !domain.IsKnownFlagAction(req.Action) {
		writeError(w, http.StatusBadRequest, "invalid_action",
			fmt.Sprintf("action must be one of: ignore, hide, ban_source (got %q)", req.Action))
		return
	}

	flag, err := a.repo.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", err.Error())
		return
	}
	if flag == nil {
		writeError(w, http.StatusNotFound, "not_found", "flag not found")
		return
	}

	operator := adminActor(r)
	finish, ok := beginAudit(w, r, "flag.resolve", "flag", id, map[string]any{"opportunity": flag.OpportunitySlug}, req)
	if !ok {
		return
	}

	// Resolve this single flag first.
	if err := a.repo.Resolve(r.Context(), id, operator, req.Action); err != nil {
		writeError(w, http.StatusInternalServerError, "resolve_failed", err.Error())
		return
	}

	resp := map[string]any{
		"ok":     true,
		"id":     id,
		"action": req.Action,
		"note":   req.Note,
	}

	// hide: actually remove the opportunity from public serving.
	if req.Action == domain.FlagActionHide && a.hider != nil {
		reason := "flag_resolved_hide"
		if strings.TrimSpace(req.Note) != "" {
			reason = "flag_resolved_hide: " + strings.TrimSpace(req.Note)
		}
		if err := a.hider.Hide(r.Context(), flag.OpportunitySlug, reason); err != nil {
			util.Log(r.Context()).WithError(err).
				WithField("slug", flag.OpportunitySlug).
				Warn("flag resolve hide: opportunity hide failed")
			resp["hidden"] = false
			resp["hide_error"] = err.Error()
		} else {
			resp["hidden"] = true
			if a.scam != nil && a.scam.Available() && flag.Reason == domain.FlagScam {
				if res, serr := a.scam.RecordOperatorRemoval(r.Context(), flag.OpportunitySlug, reason, operator); serr != nil {
					util.Log(r.Context()).WithError(serr).
						WithField("slug", flag.OpportunitySlug).
						Warn("flag resolve hide: handling-time record failed")
				} else {
					if res.HandlingSeconds != nil {
						resp["handling_seconds"] = *res.HandlingSeconds
					}
					resp["scam_score"] = res.Evaluation.Assessment.Score
					resp["scam_reasons"] = res.Evaluation.Assessment.Reasons
				}
			}
		}
	}

	// ban_source: stop the source AND resolve every flag for the slug.
	// The source ID is supplied explicitly in the request body. When
	// SourceID is empty the action still resolves the lead flag and
	// bulk-resolves the slug's remaining flags but skips the source
	// stop; the response signals this via banned_source_id == "".
	if req.Action == domain.FlagActionBanSource {
		if req.SourceID != "" {
			if err := a.sourceRepo.StopSource(r.Context(), req.SourceID, operator, time.Now().UTC()); err != nil {
				util.Log(r.Context()).WithError(err).
					WithField("source_id", req.SourceID).
					Warn("ban_source: source stop failed")
			} else {
				resp["banned_source_id"] = req.SourceID
			}
		}
		// Bulk-resolve the rest of the flags on this slug. Don't unwind
		// if it fails — the lead flag already shows the operator's
		// decision.
		n, err := a.repo.ResolveAllForOpportunity(r.Context(), flag.OpportunitySlug, operator, req.Action)
		if err != nil {
			util.Log(r.Context()).WithError(err).
				WithField("slug", flag.OpportunitySlug).
				Warn("ban_source: bulk resolve failed")
		}
		resp["bulk_resolved"] = n
	}

	logFlagAction(r, "resolve:"+string(req.Action), id, flag.OpportunitySlug)
	finish(resp)
	writeJSON(w, http.StatusOK, resp)
}

// handleTopFlagged is GET /admin/opportunities/top-flagged?limit=20.
// Returns the most-flagged opportunities (by unresolved flag count).
func (a *flagsAdmin) handleTopFlagged(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := a.repo.TopFlagged(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results": rows,
		"count":   len(rows),
	})
}

// isUniqueViolation reports whether err looks like a Postgres unique-
// constraint violation. We don't depend on pgx error codes directly —
// the message string is stable enough across pgx 5.x versions.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "duplicate key value") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "SQLSTATE 23505")
}

// logFlagAction structured-logs a flag-related action for audit.
func logFlagAction(r *http.Request, action, flagID, slug string) {
	util.Log(r.Context()).
		WithField("flag_id", flagID).
		WithField("slug", slug).
		WithField("action", action).
		WithField("operator_id", profileIDFromJWT(r)).
		Info("flag admin action")
}

// Compile-time assertion: jobsPostgres implements the lookup interface.
var _ jobsLookup = (*jobsPostgres)(nil)

// userFlagRoute wraps the flag handler with JWT verification. Flags can
// auto-hide listings, so an unverified "sub" must never be trusted: with no
// authenticator the route fails closed instead of falling back to headers.
func userFlagRoute(authenticator security.Authenticator, next http.Handler) http.Handler {
	if authenticator == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "auth_unavailable",
				"flagging is unavailable: authentication is not configured")
		})
	}
	return httpmw.NewCandidateAuth(authenticator)(next)
}
