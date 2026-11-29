package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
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
	return dbManager.Migrate(ctx, p, migrationPath, models.Schema()...)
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

// AdoptLegacyWorkspace gives ATS rows written before workspaces existed
// (every employer then shared the Stawi CV partition) an owner, so they
// stay reachable and stay private: it creates "Legacy workspace" over that
// partition, owned by the earliest job creator, with the other job
// creators as recruiters. Idempotent; a no-op when no such rows exist or
// the workspace already exists. Setup Job only (after Migrate).
func AdoptLegacyWorkspace(ctx context.Context, dbManager datastore.Manager, tenantID, partitionID string) (bool, error) {
	if tenantID == "" || partitionID == "" {
		return false, nil
	}
	p := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if p == nil {
		p = dbManager.GetPool(ctx, datastore.DefaultPoolName)
	}
	if p == nil {
		return false, errors.New("ats: datastore pool is not initialized")
	}
	db := p.DB(SystemScope(ctx, "ats legacy workspace"), false)
	var n int64
	if err := db.Model(&models.Workspace{}).Where("tenant_id = ? AND partition_id = ?", tenantID, partitionID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("ats: legacy workspace lookup: %w", err)
	}
	if n > 0 {
		return false, nil
	}
	var creators []string
	if err := db.Model(&models.Job{}).Where("tenant_id = ? AND partition_id = ? AND created_by <> ''", tenantID, partitionID).
		Order("created_at").Pluck("created_by", &creators).Error; err != nil {
		return false, fmt.Errorf("ats: legacy jobs: %w", err)
	}
	if len(creators) == 0 {
		return false, nil
	}
	ws := &models.Workspace{Name: "Legacy workspace", NameKey: "legacy workspace", OwnerProfileID: creators[0], Status: models.WorkspaceActive}
	ws.TenantID, ws.PartitionID = tenantID, partitionID
	seen := map[string]bool{}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(ws).Error; err != nil {
			return err
		}
		for i, c := range creators {
			if seen[c] {
				continue
			}
			seen[c] = true
			role := models.RoleRecruiter
			if i == 0 {
				role = models.RoleOwner
			}
			m := &models.WorkspaceMember{WorkspaceID: ws.ID, ProfileID: c, Role: role}
			m.TenantID, m.PartitionID = tenantID, partitionID
			if err := tx.Create(m).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("ats: create legacy workspace: %w", err)
	}
	return true, nil
}
