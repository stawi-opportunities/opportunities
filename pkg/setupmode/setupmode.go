// Package setupmode decides whether a process should run its one-shot
// migrate/setup work and exit instead of serving.
package setupmode

import (
	"os"
	"strconv"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
)

// LegacyMigrateEnv is the pre-Frame-setup variable that deploy manifests and
// runbooks used. Frame itself reads DO_MIGRATION / DO_SETUP, so without this
// shim a Job that only sets DO_DATABASE_MIGRATE boots the full server.
const LegacyMigrateEnv = "DO_DATABASE_MIGRATE"

// ShouldMigrate reports whether cfg (a Frame config) is in setup/migrate mode:
// argv "setup"/"migrate", DO_SETUP, DO_MIGRATION, or legacy DO_DATABASE_MIGRATE.
func ShouldMigrate(cfg any) bool {
	if frame.ShouldRunSetup(cfg) {
		return true
	}
	v, err := strconv.ParseBool(os.Getenv(LegacyMigrateEnv))
	return err == nil && v
}

// PromoteLegacyMigrate folds the legacy DO_DATABASE_MIGRATE flag into
// Frame's own DO_MIGRATION flag. Call it before frame.WithDatastore: Frame
// only opens the migration pool (prepared statements off, required for
// multi-statement SQL files) when it sees DO_MIGRATION, argv migrate/setup
// or DO_SETUP, and it does not know the legacy variable.
func PromoteLegacyMigrate(cfg *config.ConfigurationDefault) {
	if cfg == nil {
		return
	}
	if v, err := strconv.ParseBool(os.Getenv(LegacyMigrateEnv)); err == nil && v {
		cfg.DatabaseMigrate = true
	}
}
