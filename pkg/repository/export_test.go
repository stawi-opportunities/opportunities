package repository

import (
	"context"

	"gorm.io/gorm"
)

// ApplyMonitorGrantsDB is applyMonitorGrants on one session, so a test can
// run it as a role that may not grant; it reports whether the grant holds.
func ApplyMonitorGrantsDB(ctx context.Context, db *gorm.DB) (bool, error) {
	return applyMonitorGrants(ctx, db)
}
