//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// TestOpsOverview_SplitDatabases proves the ops overview reads the catalog
// (opportunities) from the product pool and every crawl-plane table
// (sources, ingest queue/events, crawl jobs/runs) from the crawl pool. In
// production those are separate databases, so a query joining both fails
// with "relation does not exist".
func TestOpsOverview_SplitDatabases(t *testing.T) {
	ctx := context.Background()
	open := func() *gorm.DB {
		g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
		require.NoError(t, err)
		return g
	}
	product, crawl := open(), open()

	require.NoError(t, product.Exec(`CREATE TABLE opportunities (
		canonical_id varchar(20) PRIMARY KEY, slug text, kind text, source_id varchar(20),
		title text, description text, how_to_apply text, issuing_entity text,
		country text, region text, city text, remote boolean NOT NULL DEFAULT false,
		apply_url text NOT NULL, posted_at timestamptz, deadline timestamptz,
		currency text, amount_min numeric, amount_max numeric, employment_type text,
		seniority text, geo_scope text, status text NOT NULL, first_seen_at timestamptz NOT NULL,
		last_seen_at timestamptz NOT NULL, attributes jsonb NOT NULL DEFAULT '{}'::jsonb,
		hidden boolean NOT NULL DEFAULT false, hidden_reason text,
		created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL
	)`).Error)
	now := time.Now().UTC()
	for _, row := range []struct {
		id, slug, title string
		hidden          bool
		seenAgo         time.Duration
	}{
		{"opp-active", "active-job", "Active job", false, time.Minute},
		{"opp-hidden", "hidden-job", "Hidden job", true, time.Hour},
	} {
		require.NoError(t, product.Exec(`INSERT INTO opportunities
			(canonical_id, slug, kind, title, apply_url, status, first_seen_at, last_seen_at, hidden, created_at, updated_at)
			VALUES (?, ?, 'job', ?, 'https://example.test/apply', 'active', ?, ?, ?, ?, ?)`,
			row.id, row.slug, row.title, now, now.Add(-row.seenAgo), row.hidden, now, now).Error)
	}

	require.NoError(t, crawl.Exec(`CREATE TABLE sources (status text)`).Error)
	require.NoError(t, crawl.Exec(`CREATE TABLE job_ingest_queue (status text)`).Error)
	require.NoError(t, crawl.Exec(`CREATE TABLE job_ingest_events (
		event_type text, occurred_at timestamptz, details jsonb, reason text
	)`).Error)
	require.NoError(t, crawl.Exec(`CREATE TABLE crawl_jobs (scheduled_at timestamptz, status text)`).Error)
	require.NoError(t, crawl.Exec(`CREATE TABLE crawl_runs (status text)`).Error)

	require.NoError(t, crawl.Exec(`INSERT INTO sources (status) VALUES ('active'), ('active'), ('paused')`).Error)
	require.NoError(t, crawl.Exec(`INSERT INTO job_ingest_queue (status) VALUES
		('pending'), ('retry'), ('processing'), ('dead'), ('processed')`).Error)
	require.NoError(t, crawl.Exec(`INSERT INTO job_ingest_events (event_type, occurred_at, details) VALUES
		('rejected', ?, '{"reasons":["fee","scam"]}'),
		('rejected', ?, '{"reason":"fee"}'),
		('rejected', ?, '{"reason":"other"}'),
		('rejected', ?, '{"reason":"old"}'),
		('processed', ?, '{}')`,
		now, now, now, now.Add(-48*time.Hour), now).Error)
	require.NoError(t, crawl.Exec(`INSERT INTO crawl_jobs (scheduled_at, status) VALUES
		(?, 'failed'), (?, 'completed'), (?, 'failed')`,
		now, now, now.Add(-48*time.Hour)).Error)
	require.NoError(t, crawl.Exec(`INSERT INTO crawl_runs (status) VALUES ('running'), ('paused'), ('completed')`).Error)

	productDB := func(context.Context, bool) *gorm.DB { return product }
	crawlDB := func(context.Context, bool) *gorm.DB { return crawl }
	admin := &jobsAdmin{db: productDB, crawlDB: crawlDB}

	rec := httptest.NewRecorder()
	admin.handleOpsOverview(rec, httptest.NewRequest(http.MethodGet, "/admin/ops/overview", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got struct {
		Counts struct {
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
		} `json:"counts"`
		RejectionReasons map[string]int64   `json:"rejection_reasons"`
		Recent           []adminOpportunity `json:"recent"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, int64(1), got.Counts.ActiveJobs)
	require.Equal(t, int64(1), got.Counts.HiddenJobs)
	require.Equal(t, int64(2), got.Counts.SourcesActive)
	require.Equal(t, int64(1), got.Counts.SourcesPaused)
	require.Equal(t, int64(3), got.Counts.SourcesTotal)
	require.Equal(t, int64(2), got.Counts.QueuePending)
	require.Equal(t, int64(1), got.Counts.QueueProcessing)
	require.Equal(t, int64(1), got.Counts.QueueDead)
	require.Equal(t, int64(3), got.Counts.Rejected24h)
	require.Equal(t, int64(1), got.Counts.Published24h)
	require.Equal(t, int64(2), got.Counts.CrawlJobs24h)
	require.Equal(t, int64(1), got.Counts.CrawlFailed24h)
	require.Equal(t, int64(2), got.Counts.ActiveRuns)
	require.Equal(t, map[string]int64{"fee": 2, "scam": 1, "other": 1}, got.RejectionReasons)
	require.Len(t, got.Recent, 2)
	require.Equal(t, "active-job", got.Recent[0].Slug)
	require.Equal(t, "hidden-job", got.Recent[1].Slug)
}
