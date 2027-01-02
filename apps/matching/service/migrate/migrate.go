// Package migrate owns the matching service's setup-Job schema migration.
package migrate

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/destination"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
	"github.com/stawi-opportunities/opportunities/pkg/scamguarantee"
	"github.com/stawi-opportunities/opportunities/pkg/transparency"
	"github.com/stawi-opportunities/opportunities/pkg/whatsappbot"
)

// SystemPrincipalService is the service name of the product-schema system
// principal; cmd/main.go allowlists it with frame.WithSystemPrincipalAllowGlobal.
const SystemPrincipalService = "opportunities-matching"

// SystemScope marks ctx for match-all setup work (Run's extension step).
func SystemScope(ctx context.Context, reason string) context.Context {
	return tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{
		ServiceName: SystemPrincipalService,
		Reason:      reason,
		AllowGlobal: true,
	})
}

// Models is the product schema GORM AutoMigrates before the capability SQL:
// catalog serving tables plus candidate, matching and billing state, and the
// destination-enrichment queue. Crawl queue tables stay on the crawl database
// and are not migrated here.
func Models() []any {
	models := []any{
		&domain.CandidateProfile{},
		&domain.CandidateApplication{},
		&domain.OpportunityFlag{},
		&jobqueue.OpportunityRecord{},
		&jobqueue.OpportunityIdentityRecord{},
		&jobqueue.OpportunityDedupeKeyRecord{},
		&jobqueue.OpportunityListingKeyRecord{},
		&jobqueue.OpportunitySourceRecord{},
		&jobqueue.EmployerListingRecord{},
		&jobqueue.SourceSweepRecord{},
		&postreview.NoticeRecord{},
		// The audit log of the setup Job's catalog repairs
		// (catalogquality), beside the rows they change.
		&adminaudit.Entry{},
		// Optimistic compare-and-set guards replace per-key database locks.
		&dataguard.Record{},
	}
	models = append(models, matching.Schema()...)
	models = append(models, applications.Schema()...)
	models = append(models, applyengine.Schema()...)
	models = append(models, savedjobs.Schema()...)
	models = append(models, billing.Schema()...)
	models = append(models, fx.Schema()...)
	models = append(models, candidatestore.Schema()...)
	models = append(models, destination.Schema()...)
	models = append(models, whatsappbot.Schema()...)
	models = append(models, portfolio.Schema()...)
	models = append(models, emailinsight.Schema()...)
	models = append(models, hirestories.Schema()...)
	models = append(models, catalogfix.Schema()...)
	// Stawi CV moderation settings (alert contacts), written by the api.
	models = append(models, moderation.Schema()...)
	// Scam-job guarantee cases (refund cases for confirmed scam listings).
	models = append(models, scamguarantee.Schema()...)
	// Daily public transparency snapshots, computed by the matching admin
	// endpoint and served publicly.
	models = append(models, transparency.Schema()...)
	return models
}

// Run applies the product schema: GORM AutoMigrate builds every table,
// column and index from Models(), then the capability SQL files in
// migrationPath add what gorm cannot express (triggers, the optional
// lakebase BM25 index). Setup Job only, on Frame's migration pool.
func Run(ctx context.Context, dbManager datastore.Manager, migrationPath string) error {
	pool := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if pool == nil {
		return errors.New("matching migrate: migration pool is not initialised " +
			"(process is not in setup/migrate mode; see pkg/setupmode)")
	}
	// The vector columns in the models need the pgvector type before
	// AutoMigrate runs, and gorm cannot create an extension. This runs on the
	// raw handle outside pool.Migrate, so it is scoped as match-all setup
	// work (it also runs under a secure tenancy mode).
	if err := pool.DB(SystemScope(ctx, "product schema extensions"), false).
		Exec(`CREATE EXTENSION IF NOT EXISTS vector`).Error; err != nil {
		return fmt.Errorf("matching migrate: create extension vector: %w", err)
	}
	if err := dropLegacyIndexes(pool.DB(SystemScope(ctx, "drop legacy indexes"), false)); err != nil {
		return err
	}
	if err := addColumnsBounded(pool.DB(SystemScope(ctx, "add columns"), false)); err != nil {
		return err
	}
	if err := pool.Migrate(ctx, migrationPath, Models()...); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	// opportunities.held_at is kept by a trigger, which gorm cannot express.
	if err := jobqueue.EnsureHeldAt(pool.DB(SystemScope(ctx, "held_at trigger"), false)); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	if err := buildIndexesConcurrently(pool.DB(SystemScope(ctx, "build indexes concurrently"), false)); err != nil {
		return err
	}
	// After the held index exists, so each batch reads it, not the catalog.
	bctx := SystemScope(ctx, "held_at backfill")
	if err := jobqueue.BackfillHeldAt(bctx, pool.DB(bctx, false)); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	return nil
}

// boundedColumns are columns added to large, busy tables before AutoMigrate
// with a lock_timeout, so the ALTER fails fast (and the setup Job is
// retried) instead of queueing every write to the table behind it.
// AutoMigrate then finds them. SQL because gorm's migrator cannot set a lock
// timeout; the models still declare the columns.
var boundedColumns = []struct{ table, column, ddl string }{
	{"opportunity_sources", "source_url", `ALTER TABLE opportunity_sources ADD COLUMN IF NOT EXISTS source_url text`},
	{"opportunities", "held_at", `ALTER TABLE opportunities ADD COLUMN IF NOT EXISTS held_at timestamptz`},
}

func addColumnsBounded(db *gorm.DB) error {
	for _, c := range boundedColumns {
		if !db.Migrator().HasTable(c.table) || db.Migrator().HasColumn(c.table, c.column) {
			continue // a fresh database gets it from AutoMigrate
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL lock_timeout = '5s'`).Error; err != nil {
				return err
			}
			return tx.Exec(c.ddl).Error
		}); err != nil {
			return fmt.Errorf("matching migrate: add %s.%s: %w", c.table, c.column, err)
		}
	}
	return nil
}

// OpportunitySourcesSourceURLIndex serves the reconcile's match of listings
// a crawl could not store to the source's held lineage
// (jobqueue.observeUnobserved).
const OpportunitySourcesSourceURLIndex = "opportunity_sources_source_url_idx"

// concurrentIndexes are built after AutoMigrate with CREATE INDEX
// CONCURRENTLY, outside a transaction, so writes to the table go on while
// they build. SQL because gorm cannot express CONCURRENTLY; the models do
// not declare them, so AutoMigrate never builds them the blocking way.
var concurrentIndexes = []struct{ name, ddl string }{
	{OpportunitySourcesSourceURLIndex,
		`CREATE INDEX CONCURRENTLY IF NOT EXISTS opportunity_sources_source_url_idx ON opportunity_sources (source_id, source_url)`},
	// The held-listing gauges' read (jobqueue.HeldQueueStats).
	{jobqueue.HeldQueueIndex, jobqueue.HeldQueueIndexDDL},
}

// supersededConcurrentIndexes are concurrent indexes a later one replaced,
// dropped CONCURRENTLY (IF EXISTS) before the build.
var supersededConcurrentIndexes = []string{
	// Ordered on created_at; jobqueue.HeldQueueIndex orders on held_at.
	jobqueue.SupersededHeldQueueIndex,
}

func buildIndexesConcurrently(db *gorm.DB) error {
	for _, name := range supersededConcurrentIndexes {
		if err := db.Exec(`DROP INDEX CONCURRENTLY IF EXISTS ` + name).Error; err != nil {
			return fmt.Errorf("matching migrate: drop superseded index %s: %w", name, err)
		}
	}
	for _, ix := range concurrentIndexes {
		// A build that failed half-way leaves an INVALID index, which IF NOT
		// EXISTS would keep for good: drop it and build again.
		var invalid bool
		if err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
			WHERE c.relname = ? AND NOT i.indisvalid)`, ix.name).Scan(&invalid).Error; err != nil {
			return fmt.Errorf("matching migrate: check index %s: %w", ix.name, err)
		}
		if invalid {
			if err := db.Exec(`DROP INDEX CONCURRENTLY IF EXISTS ` + ix.name).Error; err != nil {
				return fmt.Errorf("matching migrate: drop invalid index %s: %w", ix.name, err)
			}
		}
		if err := db.Exec(ix.ddl).Error; err != nil {
			return fmt.Errorf("matching migrate: build index %s: %w", ix.name, err)
		}
	}
	return nil
}

// legacyIndexes are indexes earlier releases created that a model no longer
// declares. AutoMigrate never drops an index, so the setup Job does, before
// it runs. Each drop is skipped when the table or index is absent.
var legacyIndexes = []struct {
	model any
	name  string
}{
	// opportunity_identities allowed one hard key per canonical (a unique
	// index on canonical_id). Cross-source dedupe maps several boards'
	// postings to one canonical; the model declares a plain index under
	// another name.
	{&jobqueue.OpportunityIdentityRecord{}, "idx_opportunity_identities_canonical_id"},
	// The peel backlog index was renamed (opportunities_peel_backlog_v2_idx)
	// when its predicate gained the peel-version re-queue; gorm never alters
	// or drops the old one, which would otherwise be maintained for nothing.
	{&jobqueue.OpportunityRecord{}, "opportunities_peel_backlog_idx"},
}

func dropLegacyIndexes(db *gorm.DB) error {
	m := db.Migrator()
	for _, idx := range legacyIndexes {
		if !m.HasTable(idx.model) || !m.HasIndex(idx.model, idx.name) {
			continue
		}
		if err := m.DropIndex(idx.model, idx.name); err != nil {
			return fmt.Errorf("matching migrate: drop legacy index %s: %w", idx.name, err)
		}
	}
	return nil
}
