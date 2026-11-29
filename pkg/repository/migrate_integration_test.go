//go:build integration

package repository_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/pitabwire/frame/v3"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/setupmode"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// TestMigrate_FreshCrawlDatabaseViaLegacyFlag runs the crawler's real
// migrate path (Frame datastore, legacy DO_DATABASE_MIGRATE as deployed)
// against an empty PostgreSQL: the models build the schema and the one
// capability SQL file (several statements) applies on the migration pool.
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
	require.EqualValues(t, 1, applied, "the crawl capability SQL file must be recorded")

	// catalog_commands takes reconcile_source with its cutoff (F26).
	require.NoError(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at)
		VALUES ('cmd-fresh', 'reconcile_source', 's1', now())`).Error)
	require.Error(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id) VALUES ('cmd-bad', 'bogus', 's1')`).Error)

	// The reconcile's ingest index comes from the QueueRecord model.
	require.Equal(t, []bool{true}, indexValidity(t, db, "idx_job_ingest_queue_source_run_open"))
}

func indexValidity(t *testing.T, db *gorm.DB, name string) []bool {
	t.Helper()
	var v []bool
	require.NoError(t, db.Raw(`SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid WHERE c.relname = ?`, name).Scan(&v).Error)
	return v
}
