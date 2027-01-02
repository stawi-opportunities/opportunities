package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	frameclient "github.com/pitabwire/frame/v3/client"
	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/sourcedryrun"
)

// dbFunc is a Frame pool's DB accessor.
type dbFunc = func(ctx context.Context, readOnly bool) *gorm.DB

// crawlControlDeps wires the crawl-control admin surface: runtime settings,
// source health and dry runs, crawl limits, and the catalog operations
// (breakers, how-to-apply backlog, re-fan/retire).
type crawlControlDeps struct {
	// CrawlDB holds the crawl plane (sources, crawl_runs, catalog_commands,
	// crawl_settings, admin_audit_log); ProductDB the catalog
	// (opportunities, opportunity_sources). The same pool in single-DB mode.
	CrawlDB    dbFunc
	ProductDB  dbFunc
	ProductSQL func(ctx context.Context) (*sql.DB, error)
	Settings   *crawlsettings.Service
	Sources    sourceAdminRepo
	Recipes    *repository.RecipeRepository
	DryRun     *sourcedryrun.Runner
	// Matching proxies re-fan/retire to the matching service (nil: 503).
	Matching *matchingAdminProxy
}

type crawlControlAdmin struct{ d crawlControlDeps }

func registerCrawlControlAdmin(mux *http.ServeMux, d crawlControlDeps) {
	a := &crawlControlAdmin{d: d}
	mux.HandleFunc("GET /admin/settings", requireAdmin(a.handleListSettings))
	mux.HandleFunc("PUT /admin/settings/{key}", requireAdmin(a.handleSetSetting))
	mux.HandleFunc("DELETE /admin/settings/{key}", requireAdmin(a.handleResetSetting))

	mux.HandleFunc("GET /admin/sources/health", requireAdmin(a.handleSourcesHealth))
	mux.HandleFunc("POST /admin/sources/dry-run", requireAdmin(a.handleDryRunNew))
	mux.HandleFunc("POST /admin/sources/{id}/dry-run", requireAdmin(a.handleDryRunSource))
	mux.HandleFunc("PUT /admin/sources/{id}/crawl-limits", requireAdminTx(a.handleCrawlLimits))

	mux.HandleFunc("GET /admin/ops/catalog-commands", requireAdmin(a.handleListCommands))
	mux.HandleFunc("POST /admin/ops/catalog-commands/{id}/release", requireAdminTx(a.handleReleaseCommand))
	mux.HandleFunc("GET /admin/ops/expiry/preview", requireAdmin(a.handleExpiryPreview))
	mux.HandleFunc("POST /admin/ops/expiry/{source_id}/release", requireAdmin(a.handleExpiryRelease))
	mux.HandleFunc("GET /admin/ops/expiry/closed", requireAdmin(a.handleClosedParks))
	mux.HandleFunc("POST /admin/ops/expiry/closed/{source_id}/release", requireAdmin(a.handleClosedRelease))
	mux.HandleFunc("GET /admin/ops/how-to-apply", requireAdmin(a.handleHowToApply))
	mux.HandleFunc("POST /admin/ops/how-to-apply/retry-given-up", requireAdmin(a.handleRetryGivenUp))
	mux.HandleFunc("POST /admin/ops/refanout", requireAdmin(a.handleRefanout))
}

// ── Runtime settings ────────────────────────────────────────────────────

func (a *crawlControlAdmin) handleListSettings(w http.ResponseWriter, r *http.Request) {
	views, err := a.d.Settings.List(r.Context())
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("admin settings: list failed")
		writeError(w, http.StatusInternalServerError, "list_failed", "could not read the settings")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":         views,
		"refresh_interval": crawlsettings.DefaultRefreshInterval.String(),
	})
}

type setSettingRequest struct {
	Value           string `json:"value"`
	ExpectedVersion *int   `json:"expected_version"`
	Confirm         bool   `json:"confirm"`
}

func (a *crawlControlAdmin) handleSetSetting(w http.ResponseWriter, r *http.Request) {
	var req setSettingRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.ExpectedVersion == nil || *req.ExpectedVersion < 0 {
		writeError(w, http.StatusBadRequest, "missing_version", "expected_version is required and not negative (0 when the setting was never set)")
		return
	}
	row, err := a.d.Settings.Set(r.Context(), crawlsettings.SetRequest{
		Key: r.PathValue("key"), Value: req.Value, ExpectedVersion: *req.ExpectedVersion,
		Confirmed: req.Confirm, ActorID: adminActor(r), Reason: adminReason(r),
	})
	if err != nil {
		writeSettingsError(w, r, err)
		return
	}
	util.Log(r.Context()).WithField("key", row.Key).WithField("value", row.Value).
		WithField("operator_id", adminActor(r)).Info("admin settings: override set")
	writeJSON(w, http.StatusOK, row)
}

func (a *crawlControlAdmin) handleResetSetting(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	version, err := strconv.Atoi(q.Get("expected_version"))
	if err != nil || version < 0 {
		writeError(w, http.StatusBadRequest, "missing_version", "expected_version query parameter is required")
		return
	}
	if err := a.d.Settings.Reset(r.Context(), crawlsettings.ResetRequest{
		Key: r.PathValue("key"), ExpectedVersion: version, Confirmed: q.Get("confirm") == "true",
		ActorID: adminActor(r), Reason: adminReason(r),
	}); err != nil {
		writeSettingsError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": r.PathValue("key")})
}

func writeSettingsError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, crawlsettings.ErrUnknownKey):
		writeError(w, http.StatusNotFound, "unknown_setting", err.Error())
	case errors.Is(err, crawlsettings.ErrInvalidValue):
		writeError(w, http.StatusBadRequest, "invalid_value", strings.TrimPrefix(err.Error(), crawlsettings.ErrInvalidValue.Error()+": "))
	case errors.Is(err, crawlsettings.ErrConfirmRequired):
		msg := "this change needs a confirmation"
		var ce *crawlsettings.ConfirmError
		if errors.As(err, &ce) {
			msg = ce.Message
		}
		writeError(w, http.StatusPreconditionRequired, "confirm_required", msg+"; resend with confirm=true")
	case errors.Is(err, crawlsettings.ErrVersionConflict):
		writeError(w, http.StatusConflict, "version_conflict", err.Error())
	default:
		util.Log(r.Context()).WithError(err).Error("admin settings: write failed")
		writeError(w, http.StatusInternalServerError, "write_failed", "could not save the setting")
	}
}

// ── Source health ───────────────────────────────────────────────────────

// handleSourcesHealth is GET /admin/sources/health?ids=a,b — each source's
// latest run (status, error code such as authorization_pending or
// opted_out), 7-day yield and active listing count. Without ids it
// covers every source that has run.
func (a *crawlControlAdmin) handleSourcesHealth(w http.ResponseWriter, r *http.Request) {
	var ids []string
	if raw := strings.TrimSpace(r.URL.Query().Get("ids")); raw != "" {
		for _, id := range strings.Split(raw, ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) > 500 {
			writeError(w, http.StatusBadRequest, "too_many_ids", "at most 500 ids per request")
			return
		}
	}
	runs, err := repository.SourceRunHealthByID(r.Context(), a.d.CrawlDB, ids)
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("admin sources health: runs query failed")
		writeError(w, http.StatusInternalServerError, "health_failed", "could not read crawl runs")
		return
	}
	listings, lerr := repository.SourceListingCounts(r.Context(), a.d.ProductDB, ids)
	if lerr != nil {
		// The catalog may be briefly unreachable; run health still helps.
		util.Log(r.Context()).WithError(lerr).Warn("admin sources health: listing counts unavailable")
	}
	type row struct {
		repository.SourceRunHealth
		ActiveListings *int64 `json:"active_listings"`
	}
	keys := ids
	if len(keys) == 0 {
		for id := range runs {
			keys = append(keys, id)
		}
	}
	out := make(map[string]row, len(keys))
	for _, id := range keys {
		h := runs[id]
		h.SourceID = id
		rw := row{SourceRunHealth: h}
		if lerr == nil {
			n := listings[id]
			rw.ActiveListings = &n
		}
		out[id] = rw
	}
	writeJSON(w, http.StatusOK, map[string]any{"health": out, "listings_available": lerr == nil})
}

// ── Dry-run verify ──────────────────────────────────────────────────────

type dryRunRequest struct {
	Pages int `json:"pages"`
	// Recipe overrides the source's active recipe: a JSON recipe, or a
	// stock recipe name.
	Recipe      json.RawMessage `json:"recipe,omitempty"`
	StockRecipe string          `json:"stock_recipe,omitempty"`
	// For POST /admin/sources/dry-run (a source not created yet).
	Type        domain.SourceType `json:"type,omitempty"`
	BaseURL     string            `json:"base_url,omitempty"`
	ListingPath string            `json:"listing_path,omitempty"`
	Country     string            `json:"country,omitempty"`
	Language    string            `json:"language,omitempty"`
	Kinds       []string          `json:"kinds,omitempty"`
}

// dryRunTimeout bounds one dry run (at most sourcedryrun.MaxPages pages with
// per-host spacing). It is the request's own wall clock, not a peer budget:
// the HTTP client's timeout still bounds each fetch.
const dryRunTimeout = 100 * time.Second

func (a *crawlControlAdmin) resolveRecipe(req dryRunRequest, src *domain.Source, active *recipe.Recipe) (*recipe.Recipe, error) {
	switch {
	case len(req.Recipe) > 0:
		var rec recipe.Recipe
		if err := json.Unmarshal(req.Recipe, &rec); err != nil {
			return nil, fmt.Errorf("recipe is not valid JSON: %w", err)
		}
		rec.Normalize()
		if err := rec.Validate(); err != nil {
			return nil, err
		}
		return &rec, nil
	case req.StockRecipe != "":
		rec := stock.Get(req.StockRecipe)
		if rec == nil {
			return nil, fmt.Errorf("no stock recipe named %q", req.StockRecipe)
		}
		return rec, nil
	case active != nil:
		return active, nil
	}
	if _, rec := stock.LookupByBaseURL(src.BaseURL); rec != nil {
		return rec, nil
	}
	return nil, nil
}

func (a *crawlControlAdmin) runDryRun(w http.ResponseWriter, r *http.Request, src domain.Source, req dryRunRequest, active *recipe.Recipe) {
	if a.d.DryRun == nil {
		writeError(w, http.StatusServiceUnavailable, "dry_run_unavailable", "dry runs are not configured on this api")
		return
	}
	rec, err := a.resolveRecipe(req, &src, active)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_recipe", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dryRunTimeout)
	defer cancel()
	rep, err := a.d.DryRun.Run(ctx, sourcedryrun.Request{Source: src, Recipe: rec, Pages: req.Pages})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "dry_run_failed", err.Error())
		return
	}
	util.Log(r.Context()).WithField("source_id", src.ID).WithField("base_url", src.BaseURL).
		WithField("verdict", rep.Verdict).WithField("refused", rep.Refused).WithField("accepted", rep.Accepted).
		WithField("operator_id", adminActor(r)).Info("admin dry run")
	writeJSON(w, http.StatusOK, rep)
}

func (a *crawlControlAdmin) handleDryRunSource(w http.ResponseWriter, r *http.Request) {
	var req dryRunRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	src, err := a.d.Sources.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", "could not load the source")
		return
	}
	if src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	var active *recipe.Recipe
	if a.d.Recipes != nil {
		active, _ = a.d.Recipes.Active(r.Context(), src.ID)
	}
	a.runDryRun(w, r, *src, req, active)
}

func (a *crawlControlAdmin) handleDryRunNew(w http.ResponseWriter, r *http.Request) {
	var req dryRunRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.BaseURL == "" || req.Type == "" {
		writeError(w, http.StatusBadRequest, "missing_field", "type and base_url are required")
		return
	}
	if !domain.IsKnownSourceType(req.Type) {
		writeError(w, http.StatusBadRequest, "unknown_type", fmt.Sprintf("type %q is not a crawl engine", req.Type))
		return
	}
	kinds := req.Kinds
	if len(kinds) == 0 {
		kinds = []string{"job"}
	}
	lang := req.Language
	if lang == "" {
		lang = "en"
	}
	src := domain.Source{
		Type: req.Type, BaseURL: req.BaseURL, ListingPath: req.ListingPath, Country: req.Country,
		Language: lang, Kinds: kinds, Status: domain.SourcePending, Config: "{}",
		RequiredAttributesByKind: map[string][]string{},
	}
	src.ID = "dry-run"
	a.runDryRun(w, r, src, req, nil)
}

// ── Crawl limits (recipe pagination) ────────────────────────────────────

type crawlLimitsRequest struct {
	// DelayMs spaces this source's page requests; it can only lengthen the
	// crawler's per-host spacing, never shorten it.
	DelayMs *int `json:"delay_ms"`
	// MaxPages caps one pass (1..recipe.MaxPagesCeiling).
	MaxPages *int `json:"max_pages"`
}

// handleCrawlLimits is PUT /admin/sources/{id}/crawl-limits: the per-source
// rate limit and page cap, stored on the source's recipe (a new recipe
// version, so it is versioned and can be rolled back).
func (a *crawlControlAdmin) handleCrawlLimits(w http.ResponseWriter, r *http.Request) {
	var req crawlLimitsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.DelayMs == nil && req.MaxPages == nil {
		writeError(w, http.StatusBadRequest, "no_fields", "delay_ms or max_pages is required")
		return
	}
	if req.DelayMs != nil && (*req.DelayMs < 0 || *req.DelayMs > 60000) {
		writeError(w, http.StatusBadRequest, "invalid_delay", "delay_ms must be between 0 and 60000")
		return
	}
	if req.MaxPages != nil && (*req.MaxPages < 1 || *req.MaxPages > recipe.MaxPagesCeiling) {
		writeError(w, http.StatusBadRequest, "invalid_max_pages", fmt.Sprintf("max_pages must be between 1 and %d", recipe.MaxPagesCeiling))
		return
	}
	id := r.PathValue("id")
	src, err := a.d.Sources.GetByID(r.Context(), id)
	if err != nil || src == nil {
		writeError(w, http.StatusNotFound, "not_found", "source not found")
		return
	}
	if a.d.Recipes == nil {
		writeError(w, http.StatusServiceUnavailable, "recipes_unavailable", "recipe store not configured")
		return
	}
	active, err := a.d.Recipes.Active(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load_failed", "could not load the recipe")
		return
	}
	if active == nil {
		writeError(w, http.StatusConflict, "no_recipe", "crawl limits live on the source's recipe; this source has none (connector engines use the global crawl settings)")
		return
	}
	next := *active
	before := map[string]int{"delay_ms": active.List.Pagination.DelayMs, "max_pages": active.List.Pagination.MaxPages}
	if req.DelayMs != nil {
		next.List.Pagination.DelayMs = *req.DelayMs
	}
	if req.MaxPages != nil {
		next.List.Pagination.MaxPages = *req.MaxPages
	}
	if err := next.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_recipe", err.Error())
		return
	}
	if err := a.d.Recipes.Activate(r.Context(), id, &next, 1.0, "operator", map[string]any{
		"source": "admin_crawl_limits", "at": time.Now().UTC(),
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "activate_failed", "could not save the recipe")
		return
	}
	after := map[string]int{"delay_ms": next.List.Pagination.DelayMs, "max_pages": next.List.Pagination.MaxPages}
	recordAudit(r, adminAudit, "source.crawl_limits", "source", id, before, after)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "source_id": id, "crawl_limits": after})
}

// ── Reconcile breaker (catalog commands) ────────────────────────────────

func (a *crawlControlAdmin) store() *jobqueue.Store {
	return jobqueue.New(a.d.CrawlDB).WithProductDB(a.d.ProductDB)
}

// handleListCommands is GET /admin/ops/catalog-commands?status=dead&kind=reconcile_source.
// Dead reconcile_source commands are the ones the blast-radius breaker
// parked; last_error says why.
func (a *crawlControlAdmin) handleListCommands(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	cmds, err := a.store().ListCatalogCommands(r.Context(), q.Get("status"), q.Get("kind"), limit)
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("admin catalog commands: list failed")
		writeError(w, http.StatusInternalServerError, "list_failed", "could not read catalog commands")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": cmds})
}

type confirmRequest struct {
	Confirm bool `json:"confirm"`
}

// handleReleaseCommand re-queues a parked reconcile with the breaker
// bypassed (the grace and missed-passes rules still apply).
func (a *crawlControlAdmin) handleReleaseCommand(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusPreconditionRequired, "confirm_required", "releasing a parked reconcile hides listings; resend with confirm=true")
		return
	}
	id := r.PathValue("id")
	st := a.store()
	before, err := st.CatalogCommandByID(r.Context(), id)
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("admin catalog commands: load failed")
		writeError(w, http.StatusInternalServerError, "load_failed", "could not load the command")
		return
	}
	if before == nil {
		writeError(w, http.StatusNotFound, "not_found", "catalog command not found")
		return
	}
	if err := st.ForceReconcile(r.Context(), id); err != nil {
		if errors.Is(err, jobqueue.ErrCommandNotParked) {
			writeError(w, http.StatusConflict, "not_parked", "only a parked (dead) reconcile_source command can be released")
			return
		}
		util.Log(r.Context()).WithError(err).Error("admin catalog commands: release failed")
		writeError(w, http.StatusInternalServerError, "release_failed", "could not release the command")
		return
	}
	after, _ := st.CatalogCommandByID(r.Context(), id)
	recordAudit(r, adminAudit, "catalog_command.release", "catalog_command", id, before, after)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "command": after})
}

// ── Expiry breaker ──────────────────────────────────────────────────────

// expiryKeys are the settings the expiry policy is made of.
var expiryKeys = []string{
	crawlsettings.KeyExpiryMode, crawlsettings.KeyExpiryMinAge, crawlsettings.KeyExpiryMissedRuns,
	crawlsettings.KeyExpiryMaxAge, crawlsettings.KeyExpiryMaxFraction, crawlsettings.KeyExpiryMaxRows,
	crawlsettings.KeyExpiryMinRows, crawlsettings.KeyExpiryMaxTotal, crawlsettings.KeyExpiryClosedGrace,
}

// expiryPolicy is the expiry policy every running worker reports it runs
// (the api cannot see the workers' env). No recent report, or workers that
// disagree (a rollout in progress), is an error: a release must not run on a
// guessed policy.
func (a *crawlControlAdmin) expiryPolicy(ctx context.Context) (jobqueue.ExpiryPolicy, error) {
	vals, err := a.d.Settings.ComponentValues(ctx, crawlsettings.ComponentWorker, expiryKeys)
	if err != nil {
		return jobqueue.ExpiryPolicy{}, err
	}
	p := crawlsettings.ProviderFromValues(vals).Snapshot()
	mode, err := jobqueue.ParseReconcileMode(p.String(crawlsettings.KeyExpiryMode))
	if err != nil {
		return jobqueue.ExpiryPolicy{}, fmt.Errorf("worker reported expiry mode: %w", err)
	}
	return jobqueue.ExpiryPolicy{
		Mode: mode, MinAge: p.Duration(crawlsettings.KeyExpiryMinAge), MissedRuns: p.Int(crawlsettings.KeyExpiryMissedRuns),
		MaxAge: p.Duration(crawlsettings.KeyExpiryMaxAge), MaxFraction: p.Float(crawlsettings.KeyExpiryMaxFraction),
		MaxRows: p.Int(crawlsettings.KeyExpiryMaxRows), MinRows: p.Int(crawlsettings.KeyExpiryMinRows),
		MaxTotal: p.Int(crawlsettings.KeyExpiryMaxTotal), ClosedGrace: p.Duration(crawlsettings.KeyExpiryClosedGrace),
	}, nil
}

func writeWorkerPolicyError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, crawlsettings.ErrNoFreshReport) {
		writeError(w, http.StatusConflict, "worker_policy_unknown",
			"the worker has not reported its settings in the last few minutes, so the expiry policy in force is unknown; check that the worker is running")
		return
	}
	if errors.Is(err, crawlsettings.ErrReportsDisagree) {
		writeError(w, http.StatusConflict, "worker_policy_disagrees",
			"worker pods report different expiry settings (a rollout may be in progress); retry once they agree")
		return
	}
	util.Log(r.Context()).WithError(err).Error("admin expiry: worker policy unavailable")
	writeError(w, http.StatusInternalServerError, "policy_unavailable", "could not read the worker's expiry policy")
}

// handleExpiryPreview measures, read-only and without the sweep locks, what
// the next retention expiry sweep would hide per source under the worker's
// policy, and which sources the breaker parks. Nothing changes.
func (a *crawlControlAdmin) handleExpiryPreview(w http.ResponseWriter, r *http.Request) {
	p, err := a.expiryPolicy(r.Context())
	if err != nil {
		writeWorkerPolicyError(w, r, err)
		return
	}
	mode := p.Mode
	res, err := a.store().PreviewExpiry(r.Context(), p, time.Now())
	if err != nil && len(res) == 0 {
		util.Log(r.Context()).WithError(err).Error("admin expiry preview failed")
		writeError(w, http.StatusInternalServerError, "preview_failed", "could not compute the expiry preview")
		return
	}
	type item struct {
		SourceID    string    `json:"source_id"`
		StaleBefore time.Time `json:"stale_before"`
		Active      int64     `json:"active"`
		WouldExpire int64     `json:"would_expire"`
		Parked      bool      `json:"parked"`
		Closed      bool      `json:"closed"`
		Skipped     bool      `json:"skipped"`
	}
	out := make([]item, 0, len(res))
	for _, s := range res {
		if s.WouldExpire == 0 && !s.Parked && !s.Closed {
			continue
		}
		out = append(out, item{SourceID: s.SourceID, StaleBefore: s.StaleBefore, Active: s.Active,
			WouldExpire: s.WouldExpire, Parked: s.Parked, Closed: s.Closed, Skipped: s.Skipped})
	}
	resp := map[string]any{"mode": mode, "policy": p, "sources": out}
	if err != nil {
		resp["partial_error"] = "some sources could not be measured"
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleExpiryRelease expires one parked source now with the breaker
// bypassed (jobqueue.Store.ReleaseExpiry). It runs only while the workers'
// expiry mode is enforce (409 otherwise): a release in dry_run or off would
// hide listings the operator has told the sweep not to hide. The mode is read
// from the workers' reports at request time; a mode change racing the release
// is accepted (the release is an explicit, audited operator action).
func (a *crawlControlAdmin) handleExpiryRelease(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusPreconditionRequired, "confirm_required", "releasing the expiry breaker hides listings; resend with confirm=true")
		return
	}
	sourceID := r.PathValue("source_id")
	policy, err := a.expiryPolicy(r.Context())
	if err != nil {
		writeWorkerPolicyError(w, r, err)
		return
	}
	finish, ok := beginAudit(w, r, "expiry.release", "source", sourceID, nil, map[string]any{"policy": policy})
	if !ok {
		return
	}
	res, err := a.store().ReleaseExpiry(r.Context(), sourceID, policy, time.Now())
	if err != nil {
		finish(map[string]any{"error": err.Error()})
	}
	switch {
	case errors.Is(err, jobqueue.ErrReleaseClosedSource):
		writeError(w, http.StatusConflict, "closed_source", "this source is closed to the crawler; release it from the closed-source list")
		return
	case errors.Is(err, jobqueue.ErrReleaseNeedsEnforce):
		writeError(w, http.StatusConflict, "expiry_not_enforcing", "expiry mode is not enforce; switch it to enforce first")
		return
	case err != nil:
		util.Log(r.Context()).WithError(err).Error("admin expiry release failed")
		writeError(w, http.StatusInternalServerError, "release_failed", "could not release the source")
		return
	}
	finish(map[string]any{"would_expire": res.WouldExpire, "active": res.Active,
		"expired": res.Expired, "deferred": res.Deferred, "stale_before": res.StaleBefore})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

// handleClosedParks lists sources that the crawl opt-out list closed to
// the crawler for longer than the closed-source grace: their listings wait
// for an operator to release them (jobqueue.ListClosedSourceParks).
func (a *crawlControlAdmin) handleClosedParks(w http.ResponseWriter, r *http.Request) {
	parks, err := a.store().ListClosedSourceParks(r.Context())
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("admin expiry: closed parks list failed")
		writeError(w, http.StatusInternalServerError, "list_failed", "could not read the closed-source parks")
		return
	}
	type parkView struct {
		SourceID     string    `json:"source_id"`
		WaitingState string    `json:"waiting_state"` // why it is closed, e.g. opted_out
		WaitingSince time.Time `json:"waiting_since"`
		Active       int64     `json:"active"`
		WouldHide    int64     `json:"would_hide"`
		ParkedAt     time.Time `json:"parked_at"`
	}
	out := make([]parkView, 0, len(parks))
	for _, p := range parks {
		out = append(out, parkView{SourceID: p.SourceID, WaitingState: p.WaitingState, WaitingSince: p.WaitingSince,
			Active: p.Active, WouldHide: p.WouldHide, ParkedAt: p.ParkedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"parks": out})
}

// closedReleaseMessages explain why a closed-source release did nothing.
var closedReleaseMessages = map[string]string{
	"not_parked":        "this source is not parked (it may have been released already)",
	"park_stale":        "the source's latest crawl is no longer closed; the park is stale and nothing was released",
	"release_busy":      "an expiry sweep is running on this source right now; nothing was released, retry in a minute",
	"release_too_large": "this source has more stale listings than one release may hide (10000); nothing was released",
}

// closedReleaseRefusal maps a refused closed-source release to its code.
func closedReleaseRefusal(err error) string {
	switch {
	case errors.Is(err, jobqueue.ErrNotParked):
		return "not_parked"
	case errors.Is(err, jobqueue.ErrParkStale):
		return "park_stale"
	case errors.Is(err, jobqueue.ErrReleaseBusy):
		return "release_busy"
	case errors.Is(err, jobqueue.ErrReleaseTooLarge):
		return "release_too_large"
	}
	return ""
}

// handleClosedRelease takes down a parked closed source's listings
// (jobqueue.ReleaseClosedSource) under the worker's reported policy.
func (a *crawlControlAdmin) handleClosedRelease(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusPreconditionRequired, "confirm_required", "releasing a closed source takes down its listings; resend with confirm=true")
		return
	}
	policy, err := a.expiryPolicy(r.Context())
	if err != nil {
		writeWorkerPolicyError(w, r, err)
		return
	}
	if policy.ClosedGrace == 0 {
		writeError(w, http.StatusConflict, "closed_rule_off",
			"the closed-source rule is off (expiry.closed_grace is 0): no source is parked as closed, so there is nothing to release")
		return
	}
	sourceID := r.PathValue("source_id")
	finish, ok := beginAudit(w, r, "expiry.release_closed", "source", sourceID, nil, nil)
	if !ok {
		return
	}
	res, err := a.store().ReleaseClosedSource(r.Context(), sourceID, adminActor(r), policy, time.Now())
	switch {
	case err != nil && closedReleaseRefusal(err) != "":
		code := closedReleaseRefusal(err)
		finish(map[string]any{"error": code})
		writeError(w, http.StatusConflict, code, closedReleaseMessages[code])
		return
	case err != nil:
		finish(map[string]any{"error": "release failed"})
		util.Log(r.Context()).WithError(err).Error("admin expiry: closed release failed")
		writeError(w, http.StatusInternalServerError, "release_failed", "could not release the source")
		return
	}
	finish(map[string]any{"expired": res.Expired, "stale_before": res.StaleBefore})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

// ── How-to-apply backlog ────────────────────────────────────────────────

func (a *crawlControlAdmin) handleHowToApply(w http.ResponseWriter, r *http.Request) {
	db, err := a.d.ProductSQL(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "catalog_unavailable", "catalog database unavailable")
		return
	}
	backlog, err := howtoapply.CountBacklog(r.Context(), db)
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("admin how-to-apply: backlog count failed")
		writeError(w, http.StatusInternalServerError, "count_failed", "could not count the backlog")
		return
	}
	givenUp, err := howtoapply.CountGivenUp(r.Context(), db)
	if err != nil {
		util.Log(r.Context()).WithError(err).Warn("admin how-to-apply: given-up count failed")
	}
	byReason, err := howtoapply.CountGivenUpByReason(r.Context(), db)
	if err != nil {
		util.Log(r.Context()).WithError(err).Warn("admin how-to-apply: given-up reasons failed")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"backlog": backlog, "total": backlog.Total(), "given_up": givenUp, "given_up_by_reason": byReason,
	})
}

type retryGivenUpRequest struct {
	Limit   int  `json:"limit"`
	Confirm bool `json:"confirm"`
}

func (a *crawlControlAdmin) handleRetryGivenUp(w http.ResponseWriter, r *http.Request) {
	var req retryGivenUpRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusPreconditionRequired, "confirm_required", "resend with confirm=true")
		return
	}
	if req.Limit <= 0 || req.Limit > howtoapply.MaxRetryGivenUp {
		writeError(w, http.StatusBadRequest, "invalid_limit", fmt.Sprintf("limit must be between 1 and %d", howtoapply.MaxRetryGivenUp))
		return
	}
	db, err := a.d.ProductSQL(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "catalog_unavailable", "catalog database unavailable")
		return
	}
	finish, ok := beginAudit(w, r, "how_to_apply.retry_given_up", "how_to_apply", "", nil, map[string]any{"limit": req.Limit})
	if !ok {
		return
	}
	n, err := howtoapply.RetryGivenUp(r.Context(), db, req.Limit)
	if err != nil {
		finish(map[string]any{"error": "retry failed"})
		util.Log(r.Context()).WithError(err).Error("admin how-to-apply: retry failed")
		writeError(w, http.StatusInternalServerError, "retry_failed", "could not re-queue the rows")
		return
	}
	finish(map[string]any{"requeued": n})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requeued": n})
}

// ── Catalogue re-fan and retire (matching) ──────────────────────────────

// refanoutParams are the query parameters forwarded to matching's
// POST /_admin/matches/refanout.
var refanoutParams = []string{"kind", "after_id", "limit", "posted_since", "seen_since", "dry_run", "retire", "unretire"}

// handleRefanout forwards a re-fan, retire or unretire call to the matching
// service with the operator's own JWT (matching checks its admin role
// itself; the shared admin token never leaves the cluster). A call that is
// not a dry run must carry confirm=true.
func (a *crawlControlAdmin) handleRefanout(w http.ResponseWriter, r *http.Request) {
	if a.d.Matching == nil {
		writeError(w, http.StatusServiceUnavailable, "matching_unavailable", "MATCHING_ADMIN_URL is not configured on this api")
		return
	}
	in := r.URL.Query()
	out := url.Values{}
	for _, k := range refanoutParams {
		if v := in.Get(k); v != "" {
			out.Set(k, v)
		}
	}
	dry := out.Get("dry_run") == "true"
	if !dry && in.Get("confirm") != "true" {
		writeError(w, http.StatusPreconditionRequired, "confirm_required", "run with dry_run=true first; applying needs confirm=true")
		return
	}
	action := "matches.refanout"
	switch {
	case out.Get("retire") == "true":
		action = "matches.retire"
	case out.Get("unretire") == "true":
		action = "matches.unretire"
	}
	finish := func(any) {}
	if !dry {
		f, ok := beginAudit(w, r, action, "matches", out.Get("kind"), nil, flatten(out))
		if !ok {
			return
		}
		finish = f
	}
	status, body, err := a.d.Matching.refanout(r.Context(), r.Header.Get("Authorization"), out)
	if err != nil {
		finish(map[string]any{"error": "matching did not answer"})
		util.Log(r.Context()).WithError(err).Error("admin refanout: matching call failed")
		writeError(w, http.StatusBadGateway, "matching_failed", "the matching service did not answer")
		return
	}
	if !dry {
		summary := refanoutSummary(body)
		summary["status"] = status
		finish(summary)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func flatten(v url.Values) map[string]string {
	m := make(map[string]string, len(v))
	for k := range v {
		m[k] = v.Get(k)
	}
	return m
}

// matchingAdminProxy calls the matching service's admin routes in-cluster.
type matchingAdminProxy struct {
	base   string
	client *http.Client
}

// maxProxyBody caps a matching response read into memory.
const maxProxyBody = 2 << 20

func (p *matchingAdminProxy) refanout(ctx context.Context, authorization string, q url.Values) (int, []byte, error) {
	u := p.base + "/_admin/matches/refanout?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("build refanout request: %w", err)
	}
	req.Header.Set("Authorization", authorization)
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("refanout request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyBody))
	if err != nil {
		return 0, nil, fmt.Errorf("read refanout response: %w", err)
	}
	if !json.Valid(body) {
		body, _ = json.Marshal(map[string]any{"error": map[string]string{"code": "matching_error", "message": strings.TrimSpace(string(body))}})
	}
	return resp.StatusCode, body, nil
}

// do forwards one request to a matching admin route. The operator's JWT is
// forwarded so matching can verify the admin role and staff profile id.
func (p *matchingAdminProxy) do(ctx context.Context, authorization, method, pathAndQuery string, body []byte) (int, []byte, error) {
	if p == nil {
		return 0, nil, errors.New("matching admin proxy not configured")
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+pathAndQuery, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("build matching admin request: %w", err)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("matching admin request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyBody))
	if err != nil {
		return 0, nil, fmt.Errorf("read matching admin response: %w", err)
	}
	if !json.Valid(out) {
		out, _ = json.Marshal(map[string]any{"error": map[string]string{"code": "matching_error", "message": strings.TrimSpace(string(out))}})
	}
	return resp.StatusCode, out, nil
}

// decodeOptionalJSON decodes a body when one is present.
func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	err := decodeJSON(r, dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// crawlPoolName is the admin surface's Frame pool for CRAWL_DATABASE_URL.
const crawlPoolName = "crawl"

// matchingProxyTimeout bounds one proxied matching call: matching keeps a
// retire call under its own 20s budget and 30s write timeout.
const matchingProxyTimeout = 40 * time.Second

// newMatchingAdminProxy builds the proxy (nil when base is empty). The
// client is Frame's, with no service credentials (the operator's JWT is
// forwarded) and no retries (a retried apply could repeat work).
func newMatchingAdminProxy(ctx context.Context, base string) *matchingAdminProxy {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil
	}
	return &matchingAdminProxy{base: base, client: frameclient.NewHTTPClient(ctx,
		frameclient.WithHTTPTimeout(matchingProxyTimeout),
		frameclient.WithHTTPNoAuth(),
		frameclient.WithHTTPRetryPolicy(&frameclient.RetryPolicy{MaxAttempts: 1}),
	)}
}

// refanoutSummary is the audit view of a matching response: its top-level
// counters and cursor, without the per-listing detail (which can be large).
func refanoutSummary(body []byte) map[string]any {
	var full map[string]any
	if err := json.Unmarshal(body, &full); err != nil {
		return map[string]any{"unparsed": true}
	}
	out := make(map[string]any, len(full))
	for k, v := range full {
		switch v.(type) {
		case map[string]any, []any:
			continue
		}
		out[k] = v
	}
	return out
}
