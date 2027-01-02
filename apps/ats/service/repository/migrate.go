package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/schemafix"
)

// Migrate applies ATS schema via Frame datastore manager (setup Job only).
func Migrate(ctx context.Context, dbManager datastore.Manager, migrationPath string) error {
	p := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if p == nil {
		// Fall back to default pool when migration pool is not configured (tests).
		p = dbManager.GetPool(ctx, datastore.DefaultPoolName)
	}
	if p == nil {
		return errors.New("ats: datastore pool is not initialized")
	}
	if err := prepareSchema(ctx, p); err != nil {
		return err
	}
	// The posting checkout ledger is pkg/billing's (paid job posts use the
	// same checkout, activation and reconcile path as the seeker products).
	schema := append(models.Schema(), billing.Schema()...)
	// Employer-verification revocations write an operator audit row in the same
	// transaction as the change (pkg/adminaudit).
	schema = append(schema, &adminaudit.Entry{})
	return dbManager.Migrate(ctx, p, migrationPath, schema...)
}

// prepareSchema retires indexes the models no longer declare (AutoMigrate
// never drops one): the application index that made a profile unable to
// re-apply after a rejection, and the idempotency and availability indexes
// that were global across tenants.
func prepareSchema(ctx context.Context, p pool.Pool) error {
	db := p.DB(SystemScope(ctx, "ats schema migration"), false)
	if err := schemafix.DropIndexes(db, &models.Application{}, "ats_app_job_profile_active"); err != nil {
		return fmt.Errorf("ats: %w", err)
	}
	if err := schemafix.DropIndexes(db, &models.IdempotencyRecord{}, "ats_idem_key"); err != nil {
		return fmt.Errorf("ats: %w", err)
	}
	if err := schemafix.DropIndexes(db, &models.Availability{}, "ats_avail_profile"); err != nil {
		return fmt.Errorf("ats: %w", err)
	}
	return nil
}
