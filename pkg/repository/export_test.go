package repository

import (
	"context"

	"gorm.io/gorm"
)

// ApplyMonitorGrantsDB is applyMonitorGrants on one session, so a test can
// run it as a role that may not grant.
func ApplyMonitorGrantsDB(ctx context.Context, db *gorm.DB) error { return applyMonitorGrants(ctx, db) }
