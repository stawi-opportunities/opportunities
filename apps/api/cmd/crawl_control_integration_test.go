//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func crawlControlHarness(t *testing.T) (*http.ServeMux, *gorm.DB, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	audit := adminaudit.NewRepository(db)
	prev := adminAudit
	adminAudit = audit
	t.Cleanup(func() { adminAudit = prev })
	mux := http.NewServeMux()
	registerAuditAdmin(mux, audit)
	registerCrawlControlAdmin(mux, crawlControlDeps{
		CrawlDB: db, ProductDB: db,
		ProductSQL: func(context.Context) (*sql.DB, error) { return sqlDB, nil },
		Settings:   crawlsettings.NewService(crawlsettings.NewRepository(db)),
		Sources:    repository.NewSourceRepository(db),
		Recipes:    repository.NewRecipeRepository(db),
	})
	return mux, g, sqlDB
}

func do(t *testing.T, mux http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, withClaims(req, "admin"))
	return rr
}

func TestSettingsAPI_ValidationConfirmAndAudit(t *testing.T) {
	mux, _, _ := crawlControlHarness(t)

	rr := do(t, mux, "GET", "/admin/settings", "")
	require.Equal(t, http.StatusOK, rr.Code)
	var list struct {
		Settings []crawlsettings.View `json:"settings"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
	require.Len(t, list.Settings, len(crawlsettings.Defs()))

	cases := []struct {
		path, body string
		want       int
	}{
		{"/admin/settings/how_to_apply.backfill_limit", `{"value":"9999","expected_version":0}`, http.StatusBadRequest},
		{"/admin/settings/how_to_apply.backfill_limit", `{"value":"abc","expected_version":0}`, http.StatusBadRequest},
		{"/admin/settings/how_to_apply.backfill_limit", `{"value":"40"}`, http.StatusBadRequest},
		{"/admin/settings/crawl.respect_robots", `{"value":"false","expected_version":0}`, http.StatusNotFound},
		{"/admin/settings/reconcile.mode", `{"value":"dry_run","expected_version":0}`, http.StatusPreconditionRequired},
		{"/admin/settings/reconcile.mode", `{"value":"dry_run","expected_version":0,"confirm":true,"reason":"first look"}`, http.StatusOK},
		{"/admin/settings/reconcile.mode", `{"value":"enforce","expected_version":0,"confirm":true}`, http.StatusConflict},
		{"/admin/settings/reconcile.mode", `{"value":"enforce","expected_version":1,"confirm":true}`, http.StatusOK},
		{"/admin/settings/reconcile.mode", `{"value":"enforce","expected_version":-1,"confirm":true}`, http.StatusBadRequest},
		// H2: loosening a breaker beyond its default needs a confirmation
		// even though the knob is not a mode switch; tightening does not.
		{"/admin/settings/expiry.max_rows", `{"value":"800","expected_version":0}`, http.StatusPreconditionRequired},
		{"/admin/settings/expiry.max_fraction", `{"value":"0.6","expected_version":0,"confirm":true}`, http.StatusBadRequest},
		{"/admin/settings/expiry.max_rows", `{"value":"200","expected_version":0}`, http.StatusOK},
		{"/admin/settings/expiry.max_rows", `{"value":"800","expected_version":1,"confirm":true}`, http.StatusOK},
	}
	for _, c := range cases {
		rr := do(t, mux, "PUT", c.path, c.body)
		require.Equal(t, c.want, rr.Code, "%s %s: %s", c.path, c.body, rr.Body)
	}

	rr = do(t, mux, "GET", "/admin/audit?resource_type=setting", "")
	require.Equal(t, http.StatusOK, rr.Code)
	var audit struct {
		Entries []adminaudit.Entry `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &audit))
	require.Len(t, audit.Entries, 4, "refused writes leave no audit row")
	var modeEntries []adminaudit.Entry
	for _, e := range audit.Entries {
		if e.ResourceID == "reconcile.mode" {
			modeEntries = append(modeEntries, e)
		}
	}
	require.Len(t, modeEntries, 2)
	require.Equal(t, "p1", modeEntries[0].ActorID)
	require.JSONEq(t, `{"value":"dry_run","version":1}`, string(modeEntries[0].Before))
	require.JSONEq(t, `{"value":"enforce","version":2}`, string(modeEntries[0].After))
	require.Equal(t, "first look", modeEntries[1].Reason, "the reason rides in the JSON body")

	rr = do(t, mux, "DELETE", "/admin/settings/reconcile.mode?expected_version=2", "")
	require.Equal(t, http.StatusPreconditionRequired, rr.Code)
	rr = do(t, mux, "DELETE", "/admin/settings/reconcile.mode?expected_version=2&confirm=true", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
}

func TestOpsAPI_ReleaseParkedReconcileAndBacklog(t *testing.T) {
	mux, g, _ := crawlControlHarness(t)
	require.NoError(t, g.Exec(`INSERT INTO catalog_commands (id, kind, source_id, status, outcome, last_error, cutoff_at)
		VALUES ('cmd-parked', 'reconcile_source', 's1', 'dead', 'parked', 'breaker: would hide 900 of 1000', now()),
		       ('cmd-done', 'reconcile_source', 's2', 'done', 'applied', NULL, now())`).Error)

	rr := do(t, mux, "GET", "/admin/ops/catalog-commands?status=dead&kind=reconcile_source", "")
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), "cmd-parked")
	require.NotContains(t, rr.Body.String(), "cmd-done")

	require.Equal(t, http.StatusPreconditionRequired, do(t, mux, "POST", "/admin/ops/catalog-commands/cmd-parked/release", `{}`).Code)
	require.Equal(t, http.StatusConflict, do(t, mux, "POST", "/admin/ops/catalog-commands/cmd-done/release", `{"confirm":true}`).Code)
	rr = do(t, mux, "POST", "/admin/ops/catalog-commands/cmd-parked/release", `{"confirm":true,"reason":"reviewed the crawl"}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var row struct {
		Status string
		Force  bool
	}
	require.NoError(t, g.Raw(`SELECT status, force FROM catalog_commands WHERE id = 'cmd-parked'`).Scan(&row).Error)
	require.Equal(t, "pending", row.Status)
	require.True(t, row.Force)

	rr = do(t, mux, "GET", "/admin/audit?resource_type=catalog_command", "")
	require.Contains(t, rr.Body.String(), "catalog_command.release")
	require.Contains(t, rr.Body.String(), "reviewed the crawl")

	rr = do(t, mux, "GET", "/admin/ops/how-to-apply", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"given_up":0`)
	require.Equal(t, http.StatusBadRequest, do(t, mux, "POST", "/admin/ops/how-to-apply/retry-given-up", `{"limit":0,"confirm":true}`).Code)
	rr = do(t, mux, "POST", "/admin/ops/how-to-apply/retry-given-up", `{"limit":10,"confirm":true}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// Expiry: without a fresh report from the worker the policy in force is
	// unknown, so the preview and a release are refused.
	rr = do(t, mux, "GET", "/admin/ops/expiry/preview", "")
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "worker_policy_unknown")
	require.Equal(t, http.StatusConflict, do(t, mux, "POST", "/admin/ops/expiry/s1/release", `{"confirm":true}`).Code)

	// The worker runs dry_run from its env (no override): the api follows the
	// worker's report, not its own defaults (enforce), and refuses a release.
	reports := crawlsettings.NewRepository(func(context.Context, bool) *gorm.DB { return g })
	require.NoError(t, reports.Report(context.Background(), crawlsettings.ComponentWorker,
		map[string]string{crawlsettings.KeyExpiryMode: "dry_run", crawlsettings.KeyExpiryMinAge: "240h"}, time.Now()))
	rr = do(t, mux, "GET", "/admin/ops/expiry/preview", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"mode":"dry_run"`)
	rr = do(t, mux, "POST", "/admin/ops/expiry/s1/release", `{"confirm":true}`)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "expiry_not_enforcing")

	// A stale report is not trusted.
	require.NoError(t, reports.Report(context.Background(), crawlsettings.ComponentWorker,
		map[string]string{crawlsettings.KeyExpiryMode: "enforce"}, time.Now().Add(-time.Hour)))
	require.Equal(t, http.StatusConflict, do(t, mux, "POST", "/admin/ops/expiry/s1/release", `{"confirm":true}`).Code)

	// The settings list shows what the worker reported.
	rr = do(t, mux, "GET", "/admin/settings", "")
	require.Contains(t, rr.Body.String(), `"worker":{"value":"enforce"`)

	rr = do(t, mux, "GET", "/admin/sources/health", "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// Re-fan is refused (503) without MATCHING_ADMIN_URL.
	require.Equal(t, http.StatusServiceUnavailable, do(t, mux, "POST", "/admin/ops/refanout?dry_run=true", "").Code)
}

// Per-source crawl limits are a new recipe version (rollback-able) and are audited.
func TestCrawlLimitsAPI_NewRecipeVersion(t *testing.T) {
	mux, g, _ := crawlControlHarness(t)
	ctx := context.Background()
	db := func(context.Context, bool) *gorm.DB { return g }
	srcRepo := repository.NewSourceRepository(db)
	src := &domain.Source{Type: domain.SourceGenericHTML, BaseURL: "https://jobs.example", Status: domain.SourceActive, Kinds: []string{"job"}, Config: "{}"}
	require.NoError(t, srcRepo.Create(ctx, src))

	require.Equal(t, http.StatusConflict, do(t, mux, "PUT", "/admin/sources/"+src.ID+"/crawl-limits", `{"max_pages":5}`).Code, "no recipe yet")

	require.NoError(t, stock.LoadDir("../../../definitions/stock-recipes"))
	rec := stock.Get("arbeitnow")
	require.NotNil(t, rec)
	recipes := repository.NewRecipeRepository(db)
	require.NoError(t, recipes.Activate(ctx, src.ID, rec, 1, "test", nil))

	require.Equal(t, http.StatusBadRequest, do(t, mux, "PUT", "/admin/sources/"+src.ID+"/crawl-limits", `{"max_pages":0}`).Code)
	require.Equal(t, http.StatusBadRequest, do(t, mux, "PUT", "/admin/sources/"+src.ID+"/crawl-limits", `{"delay_ms":-1}`).Code)
	rr := do(t, mux, "PUT", "/admin/sources/"+src.ID+"/crawl-limits", `{"max_pages":5,"delay_ms":1500}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	active, err := recipes.Active(ctx, src.ID)
	require.NoError(t, err)
	require.Equal(t, 5, active.List.Pagination.MaxPages)
	require.Equal(t, 1500, active.List.Pagination.DelayMs)
	hist, err := recipes.History(ctx, src.ID)
	require.NoError(t, err)
	require.Len(t, hist, 2, "the limits change is a new, rollback-able version")

	rr = do(t, mux, "GET", "/admin/audit?resource_type=source&resource_id="+src.ID, "")
	require.Contains(t, rr.Body.String(), `"source.crawl_limits"`)
	require.Contains(t, rr.Body.String(), `"max_pages":50`)
}
