package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
)

// Migrate builds the crawl-plane schema from Models() with AutoMigrate, then
// applies the capability SQL (triggers, the crawl_signals view).
//
// Crawl Neon owns sources, frontier, ingest queue/events, and crawl_jobs.
// Product catalog tables (opportunities, identities, lineage) are migrated by
// apps/matching against product Neon — not here.
//
// It runs on Frame's migration pool (prepared statements off) because the
// capability SQL file holds several statements, which PostgreSQL refuses to
// prepare (SQLSTATE 42601).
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
		&SeedRetirement{},
		&domain.CrawlRun{},
		&jobqueue.QueueRecord{},
		&jobqueue.IngestEventRecord{},
		&jobqueue.CatalogCommandRecord{},
		&jobqueue.ClosedSourceParkRecord{},
		&jobqueue.UnobservedListingRecord{},
		// Admin runtime settings and the audit log of every admin change.
		&crawlsettings.Setting{},
		&crawlsettings.EffectiveReport{},
		&adminaudit.Entry{},
		// The owner-managed crawl opt-out list.
		&optout.Entry{},
		// Optimistic compare-and-set guards replace per-key database locks.
		&dataguard.Record{},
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
	// Every setup run, not a one-shot migration file: a role created after
	// an earlier run still gets its grants (ApplyAPIRoleGrants,
	// ApplyMonitorGrants).
	if err := ApplyAPIRoleGrants(ctx, dbPool); err != nil {
		return err
	}
	return ApplyMonitorGrants(ctx, dbPool)
}
