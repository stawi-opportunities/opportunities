package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// ReconcileReleaseActor is the audit actor of the reviewed releases of
// parked reconciles (pkg/jobqueue/released_reconciles.json). Its audit row
// also marks a command as released, so a command is released once.
const ReconcileReleaseActor = "system:reviewed-reconcile-release"

// ApplyReleasedReconciles releases, once each and audited, the parked
// reconcile_source commands an operator reviewed (the crawler setup Job): the
// same change as the admin Release action (jobqueue.Store.ForceReconcile,
// which bypasses only the blast-radius breaker; the grace and missed-passes
// rules still apply when the worker runs it) and a catalog_command.release
// audit row in the same transaction. A command that is not a parked
// reconcile of the listed source (already released, superseded, another
// source) is left alone. It returns how many it released.
func ApplyReleasedReconciles(ctx context.Context, dbFn func(context.Context, bool) *gorm.DB, list []jobqueue.ReleasedReconcile) (int, error) {
	db := repository.TxAware(dbFn)
	audit := adminaudit.NewRepository(db)
	released := 0
	for _, rel := range list {
		done, err := audit.List(ctx, adminaudit.Filter{
			ActorID: ReconcileReleaseActor, ResourceType: "catalog_command", ResourceID: rel.CommandID, Limit: 1,
		})
		if err != nil {
			return released, err
		}
		if len(done) > 0 {
			continue
		}
		ok := false
		err = db(ctx, false).Transaction(func(tx *gorm.DB) error {
			tctx := repository.WithTx(ctx, tx)
			st := jobqueue.New(db)
			before, err := st.CatalogCommandByID(tctx, rel.CommandID)
			if err != nil {
				return err
			}
			if before == nil || before.SourceID != rel.SourceID || before.Kind != string(jobqueue.CommandReconcileSource) ||
				before.Outcome != string(jobqueue.CommandParked) {
				return nil
			}
			if err := st.ForceReconcile(tctx, rel.CommandID); err != nil {
				if errors.Is(err, jobqueue.ErrCommandNotParked) {
					return nil
				}
				return err
			}
			after, err := st.CatalogCommandByID(tctx, rel.CommandID)
			if err != nil {
				return err
			}
			entry, err := adminaudit.NewEntry(adminaudit.Change{
				ActorID: ReconcileReleaseActor, Action: "catalog_command.release",
				ResourceType: "catalog_command", ResourceID: rel.CommandID,
				Before: before, After: after,
				Reason: fmt.Sprintf("reviewed %s: %s", rel.ReviewedAt, rel.Reason),
			})
			if err != nil {
				return err
			}
			if err := adminaudit.RecordTx(tx, entry); err != nil {
				return err
			}
			ok = true
			return nil
		})
		if err != nil {
			return released, fmt.Errorf("release reconcile %s: %w", rel.CommandID, err)
		}
		if ok {
			released++
			util.Log(ctx).WithField("command_id", rel.CommandID).WithField("source_id", rel.SourceID).
				Info("reviewed reconcile released")
		}
	}
	return released, nil
}
