// Package migrate owns the matching service's setup-Job schema migration.
package migrate

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v2/datastore"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
)

// Models is the product schema GORM AutoMigrates before the capability SQL:
// catalog serving tables plus candidate, matching and billing state. Crawl
// queue tables stay on the crawl database and are not migrated here.
func Models() []any {
	models := []any{
		&domain.CandidateProfile{},
		&domain.CandidateApplication{},
		&domain.OpportunityFlag{},
		&jobqueue.OpportunityRecord{},
		&jobqueue.OpportunityIdentityRecord{},
		&jobqueue.OpportunitySourceRecord{},
	}
	models = append(models, matching.Schema()...)
	models = append(models, applications.Schema()...)
	models = append(models, savedjobs.Schema()...)
	models = append(models, billing.Schema()...)
	return models
}

// Run applies the product schema: GORM AutoMigrate for ordinary tables,
// then the capability SQL files in migrationPath. Setup Job only.
//
// It must run on Frame's migration pool: that pool has prepared statements
// off, so a migration file holding several statements (a DO block followed
// by an ALTER, as in 20260808_0026) executes. The default pool prepares
// every Exec and PostgreSQL rejects it with "cannot insert multiple commands
// into a prepared statement" (SQLSTATE 42601).
func Run(ctx context.Context, dbManager datastore.Manager, migrationPath string) error {
	pool := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if pool == nil {
		return errors.New("matching migrate: migration pool is not initialised " +
			"(process is not in setup/migrate mode; see pkg/setupmode)")
	}
	if err := pool.Migrate(ctx, migrationPath, Models()...); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	// Indexes built CONCURRENTLY cannot go in a migration file: Frame runs
	// each file inside a transaction. Build them here, after the schema
	// exists, on a plain connection.
	sqlDB, err := pool.DB(ctx, false).DB()
	if err != nil {
		return fmt.Errorf("matching migrate: sql handle: %w", err)
	}
	if err := howtoapply.EnsureBacklogIndex(ctx, sqlDB); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	return nil
}
