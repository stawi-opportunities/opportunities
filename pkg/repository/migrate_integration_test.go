//go:build integration

package repository_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pitabwire/frame/v2"
	fconfig "github.com/pitabwire/frame/v2/config"
	"github.com/pitabwire/frame/v2/datastore"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/setupmode"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// TestMigrate_FreshCrawlDatabaseViaLegacyFlag runs the crawler's real
// migrate path (Frame datastore, legacy DO_DATABASE_MIGRATE as deployed)
// against an empty PostgreSQL. The capability SQL files hold many
// statements each; they must apply on the migration pool.
func TestMigrate_FreshCrawlDatabaseViaLegacyFlag(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")

	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("crawler-migrate-test"),
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, true)
	var pending int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM migrations WHERE applied_at IS NULL`).Scan(&pending).Error)
	require.Zero(t, pending, "every crawl capability migration must apply")
	var applied int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM migrations WHERE applied_at IS NOT NULL`).Scan(&applied).Error)
	require.EqualValues(t, 5, applied, "all five crawl SQL migrations must be recorded")

	// catalog_commands takes reconcile_source with its cutoff (F26).
	require.NoError(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at)
		VALUES ('cmd-fresh', 'reconcile_source', 's1', now())`).Error)
	require.Error(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id) VALUES ('cmd-bad', 'bogus', 's1')`).Error)

	// The reconcile's ingest index is built CONCURRENTLY after the
	// migration transaction (M6), and is valid.
	require.Equal(t, []bool{true}, indexValidity(t, db, repository.IngestRunIndex))
}

func indexValidity(t *testing.T, db *gorm.DB, name string) []bool {
	t.Helper()
	var v []bool
	require.NoError(t, db.Raw(`SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid WHERE c.relname = ?`, name).Scan(&v).Error)
	return v
}

// M6: the job_ingest_queue index must not be built inside the migration
// transaction (a SHARE lock that blocks enqueue, claim and ack for the whole
// build). It is created CONCURRENTLY afterwards; an invalid index left by an
// interrupted concurrent build is dropped and rebuilt; a valid one is kept.
func TestMigrate_IngestRunIndexIsConcurrentAndSelfHealing(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")
	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawler-index-test"), frame.WithConfig(&cfg), frame.WithDatastore())
	defer svc.Stop(ctx)

	for _, f := range []string{"20261129_0025_catalog_reconcile_source.sql"} {
		body, err := os.ReadFile(filepath.Join(cfg.DatabaseMigrationPath, f))
		require.NoError(t, err)
		require.NotContains(t, strings.ToUpper(string(body)), "CREATE INDEX", "no index build inside the migration transaction")
	}

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)
	require.Equal(t, []bool{true}, indexValidity(t, db, repository.IngestRunIndex))

	// An interrupted CREATE INDEX CONCURRENTLY leaves an invalid index.
	require.NoError(t, db.Exec(`UPDATE pg_index SET indisvalid = false WHERE indexrelid = ?::regclass`, repository.IngestRunIndex).Error)
	require.Equal(t, []bool{false}, indexValidity(t, db, repository.IngestRunIndex))

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	require.Equal(t, []bool{true}, indexValidity(t, db, repository.IngestRunIndex), "the invalid leftover is rebuilt")

	// Idempotent when valid.
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	require.Equal(t, []bool{true}, indexValidity(t, db, repository.IngestRunIndex))
}

// An existing crawl database (catalog_commands created when deactivate_source
// was the only kind) accepts reconcile_source after the setup Job migrates it:
// GORM adds cutoff_at, the SQL migration widens the CHECK it never alters.
func TestMigrate_ExistingCrawlDatabaseAcceptsReconcileSource(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")
	dsn := testhelpers.PostgresDSN(t, ctx)

	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{dsn}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawler-upgrade-test"), frame.WithConfig(&cfg), frame.WithDatastore())
	defer svc.Stop(ctx)
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)

	// The previous release's table.
	require.NoError(t, db.Exec(`CREATE TABLE catalog_commands (
		id varchar(20) PRIMARY KEY,
		kind varchar(32) NOT NULL CONSTRAINT catalog_commands_kind_valid CHECK (kind IN ('deactivate_source')),
		source_id varchar(20) NOT NULL, reason text NOT NULL DEFAULT '', followup boolean NOT NULL DEFAULT false,
		status varchar(16) NOT NULL DEFAULT 'pending', attempt bigint NOT NULL DEFAULT 0,
		available_at timestamptz NOT NULL DEFAULT now(), lease_expires_at timestamptz, claimed_by text,
		last_error text, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
		processed_at timestamptz)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id) VALUES ('cmd-old', 'deactivate_source', 's1')`).Error)
	require.Error(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id) VALUES ('cmd-x', 'reconcile_source', 's1')`).Error)

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	require.NoError(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at)
		VALUES ('cmd-new', 'reconcile_source', 's1', now())`).Error)
	var kinds int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM catalog_commands`).Scan(&kinds).Error)
	require.EqualValues(t, 2, kinds, "existing commands survive the migration")
}
