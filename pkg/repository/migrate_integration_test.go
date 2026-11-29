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
	require.EqualValues(t, 4, applied, "all four crawl SQL migrations must be recorded")
}
