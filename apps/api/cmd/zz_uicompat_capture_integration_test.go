//go:build integration

package main

// UI-compat capture (not for commit): drives the v8.3.0 handlers against a
// migrated Postgres and writes each raw response to $UICOMPAT_OUT.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUICompatCapture(t *testing.T) {
	out := os.Getenv("UICOMPAT_OUT")
	if out == "" {
		t.Skip("UICOMPAT_OUT not set")
	}
	require.NoError(t, os.MkdirAll(out, 0o755))
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	seedRelated(t, ctx, db,
		relListing{id: "src", title: "Senior Accountant", company: "Acme Ltd", country: "KE", city: "Nairobi", category: "Finance", embedding: atAngle(0, 1, 1)},
		relListing{id: "near", title: "Financial Accountant", company: "Beta Group", country: "KE", city: "Nairobi", category: "Finance", embedding: atAngle(0, 2, 0.9)},
		relListing{id: "acme-clerk", title: "Accounts Clerk", company: "ACME Limited", country: "KE", category: "Finance", embedding: atAngle(0, 3, 0.95)},
		relListing{id: "far", title: "Backend Engineer", company: "Gamma", country: "KE", category: "Programming", embedding: atAngle(5, 6, 1)},
		relListing{id: "noemb", title: "Accountant Trainee", company: "Delta", country: "KE", category: "Finance"},
	)
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET description = '<p>Full body for '||slug||'. Prepare monthly accounts and reconcile ledgers across the group.</p>'`)
	require.NoError(t, err)

	type call struct {
		name, target, pathKey, pathVal string
		h                              http.HandlerFunc
	}
	calls := []call{
		{"search", "/api/search?q=accountant&limit=5", "", "", searchHandler(jm, nil, nil)},
		{"search_recent", "/api/search?sort=recent&limit=5", "", "", searchHandler(jm, nil, nil)},
		{"feed", "/api/feed?country=KE", "", "", feedHandler(jm)},
		{"feed_tier", "/api/feed/tier?tier=global&limit=5", "", "", feedTierHandler(jm)},
		{"latest", "/api/opportunities/latest?limit=5", "", "", latestHandler(jm)},
		{"top", "/api/opportunities/top?limit=5", "", "", topHandler(jm)},
		{"categories", "/api/categories", "", "", categoriesHandler(jm, nil)},
		{"category_jobs", "/api/categories/finance/opportunities?limit=5", "slug", "finance", categoryJobsHandler(jm)},
		{"detail", "/api/opportunities/src", "id", "src", jobByIDHandler(jm)},
		{"related", "/api/opportunities/src/related", "id", "src", relatedHandler(jm)},
		{"related_noemb", "/api/opportunities/noemb/related", "id", "noemb", relatedHandler(jm)},
		{"related_404", "/api/opportunities/missing/related", "id", "missing", relatedHandler(jm)},
		{"stats", "/api/stats", "", "", jobStatsHandler(jm)},
	}
	for _, c := range calls {
		req := httptest.NewRequest(http.MethodGet, c.target, nil)
		if c.pathKey != "" {
			req.SetPathValue(c.pathKey, c.pathVal)
		}
		rec := httptest.NewRecorder()
		c.h(rec, req)
		t.Logf("%s -> %d", c.name, rec.Code)
		require.NoError(t, os.WriteFile(filepath.Join(out, c.name+".json"), rec.Body.Bytes(), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(out, c.name+".status"), []byte(http.StatusText(rec.Code)), 0o644))
	}
}
