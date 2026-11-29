package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// Migrate AutoMigrates crawl-plane table shape, then applies capability SQL.
//
// Crawl Neon owns sources, frontier, ingest queue/events, and crawl_jobs.
// Product catalog tables (opportunities, identities, lineage) are migrated by
// apps/matching against product Neon — not here.
//
// pool.Migrate AutoMigrates models before applying PostgreSQL-specific SQL.
// It runs on Frame's migration pool (prepared statements off) because the
// capability SQL files hold several statements each, which PostgreSQL
// refuses to prepare (SQLSTATE 42601).
func Migrate(ctx context.Context, dbManager datastore.Manager, migrationsDirPath string) error {
	dbPool := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if dbPool == nil {
		return errors.New("crawl migrate: migration pool is not initialised " +
			"(process is not in setup/migrate mode; see pkg/setupmode)")
	}
	return migratePool(ctx, dbPool, migrationsDirPath)
}

// Models is the crawl-plane schema GORM AutoMigrates before the capability
// SQL. None of them is tenanted, so Frame installs no RLS policy on these
// tables: the crawler, worker and frontier-worker read and write them with
// no claims.
func Models() []any {
	models := []any{
		&domain.Source{},
		&domain.CrawlJob{},
		&SourceRecipe{},
		&domain.CrawlRun{},
		&jobqueue.QueueRecord{},
		&jobqueue.IngestEventRecord{},
		&jobqueue.CatalogCommandRecord{},
	}
	return append(models, frontier.Schema()...)
}

func migratePool(ctx context.Context, dbPool pool.Pool, migrationsDirPath string) error {
	log := util.Log(ctx)
	log.WithField("path", migrationsDirPath).Info("running crawl database migrations")

	// Crawl control + durable ingest only. No product catalog models.
	if err := dbPool.Migrate(ctx, migrationsDirPath, Models()...); err != nil {
		return fmt.Errorf("pool migrate: %w", err)
	}
	if err := ensureConcurrentIndexes(ctx, dbPool); err != nil {
		return fmt.Errorf("concurrent indexes: %w", err)
	}

	return nil
}
