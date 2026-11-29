package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/schemafix"
)

// Migrate applies calendar schema (setup Job only).
func Migrate(ctx context.Context, dbManager datastore.Manager, migrationPath string) error {
	p := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if p == nil {
		p = dbManager.GetPool(ctx, datastore.DefaultPoolName)
	}
	if p == nil {
		return errors.New("calendar: datastore pool is not initialized")
	}
	if err := prepareSchema(ctx, p); err != nil {
		return err
	}
	return dbManager.Migrate(ctx, p, migrationPath, models.Schema()...)
}

// prepareSchema retires the indexes that were unique across tenants
// (replaced by tenant-scoped ones in the models) and clears duplicate
// booking idempotency keys left by the unlocked CreateBooking, so the new
// unique index can be built.
func prepareSchema(ctx context.Context, p pool.Pool) error {
	db := p.DB(SystemScope(ctx, "calendar schema migration"), false)
	if err := schemafix.DropIndexes(db, &models.Resource{}, "cal_res_subject"); err != nil {
		return err
	}
	if err := schemafix.DropIndexes(db, &models.Availability{}, "cal_avail_res"); err != nil {
		return err
	}
	if err := schemafix.DropIndexes(db, &models.Booking{}, "idx_cal_bookings_idempotency_key"); err != nil {
		return err
	}
	n, err := schemafix.ClearDuplicates(db, models.Booking{}.TableName(),
		[]string{"tenant_id", "partition_id"}, "idempotency_key", "")
	if err != nil {
		return fmt.Errorf("calendar: %w", err)
	}
	if n > 0 {
		util.Log(ctx).WithField("rows", n).Warn("calendar: cleared duplicate booking idempotency keys")
	}
	return nil
}
