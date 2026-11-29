// Package migrate owns the matching service's setup-Job schema migration.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
)

// SystemPrincipalService is the service name of the product-schema system
// principal; cmd/main.go allowlists it with frame.WithSystemPrincipalAllowGlobal.
const SystemPrincipalService = "opportunities-matching"

// SystemScope marks ctx for match-all setup work (the raw-handle steps of Run,
// including CREATE INDEX CONCURRENTLY).
func SystemScope(ctx context.Context, reason string) context.Context {
	return tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{
		ServiceName: SystemPrincipalService,
		Reason:      reason,
		AllowGlobal: true,
	})
}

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
	sqlDB, err := pool.DB(ctx, false).DB()
	if err != nil {
		return fmt.Errorf("matching migrate: sql handle: %w", err)
	}
	// Add the opportunities peel columns before AutoMigrate, under a
	// lock_timeout, so the ALTER cannot queue the live catalog behind it
	// (AutoMigrate's own ALTER has no timeout; it then finds the columns).
	// The steps outside pool.Migrate run on the raw handle; scope them as
	// match-all setup work so they also run under a secure tenancy mode.
	sysCtx := SystemScope(ctx, "product schema setup")
	if err := ensureOpportunityColumns(sysCtx, sqlDB); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	if err := pool.Migrate(ctx, migrationPath, Models()...); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	// Indexes built CONCURRENTLY cannot go in a migration file: Frame runs
	// each file inside a transaction. Build them here, after the schema
	// exists, under the match-all system principal: Frame sends its
	// statements unbound, outside a transaction.
	if err := howtoapply.EnsureBacklogIndex(sysCtx, sqlDB); err != nil {
		return fmt.Errorf("matching migrate: %w", err)
	}
	return nil
}

// ensureOpportunityColumns adds the how-to-apply columns to an existing
// opportunities table, retrying when the short lock_timeout expires. A fresh
// database has no table yet; AutoMigrate creates it with the columns.
func ensureOpportunityColumns(ctx context.Context, db *sql.DB) error {
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('opportunities') IS NOT NULL`).Scan(&exists); err != nil {
		return fmt.Errorf("inspect opportunities: %w", err)
	}
	if !exists {
		return nil
	}
	var err error
	for attempt := 1; attempt <= 5; attempt++ {
		if err = howtoapply.EnsureColumn(ctx, db); err == nil {
			return nil
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" { // lock_not_available
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 2 * time.Second):
		}
	}
	return fmt.Errorf("add opportunities peel columns: %w", err)
}
