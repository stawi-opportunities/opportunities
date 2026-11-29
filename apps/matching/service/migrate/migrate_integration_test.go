//go:build integration

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/suite"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/migrate"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/setupmode"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type MigrateSuite struct {
	suite.Suite
}

func TestMigrateSuite(t *testing.T) {
	suite.Run(t, new(MigrateSuite))
}

func migrationsDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "migrations", "0001")
}

func sqlMigrationNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	return names
}

// TestRun_FreshDatabaseAppliesFullMigrationSet drives the production
// setup path: a Frame service built from the matching config in setup
// mode, migrated by migrate.Run against an empty PostgreSQL. Multi-statement
// migration files (DO blocks followed by ALTERs, e.g. 20260808_0026) must
// apply; a pool with prepared statements rejects them.
func (s *MigrateSuite) TestRun_FreshDatabaseAppliesFullMigrationSet() {
	cases := []struct {
		name  string
		setup func(t *testing.T, cfg *candidatesconfig.CandidatesConfig)
	}{
		{
			name: "setup mode (DO_SETUP)",
			setup: func(_ *testing.T, cfg *candidatesconfig.CandidatesConfig) {
				cfg.DoSetup = true
			},
		},
		{
			// The setup Job must also work if matching moves to a secure
			// tenancy mode: claimless statements are refused there, so the
			// raw-handle steps run under migrate.SystemScope.
			name: "setup mode under hybrid tenancy",
			setup: func(t *testing.T, cfg *candidatesconfig.CandidatesConfig) {
				t.Setenv("FRAME_TENANCY_SECURITY_MODE", "hybrid")
				cfg.DoSetup = true
			},
		},
		{
			name: "legacy DO_DATABASE_MIGRATE only",
			setup: func(t *testing.T, cfg *candidatesconfig.CandidatesConfig) {
				t.Setenv(setupmode.LegacyMigrateEnv, "true")
				setupmode.PromoteLegacyMigrate(&cfg.ConfigurationDefault)
			},
		},
	}

	for _, tc := range cases {
		s.Run(tc.name, func() {
			t := s.T()
			ctx := context.Background()
			dir := migrationsDir(t)

			var cfg candidatesconfig.CandidatesConfig
			cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
			cfg.DatabaseMigrationPath = dir
			tc.setup(t, &cfg)
			s.Require().True(setupmode.ShouldMigrate(&cfg), "process must be in migrate mode")

			ctx, svc := frame.NewServiceWithContext(ctx,
				frame.WithName("matching-migrate-test"),
				frame.WithConfig(&cfg),
				frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
				frame.WithDatastore(),
			)
			defer svc.Stop(ctx)

			s.Require().NoError(migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

			checkCtx := migrate.SystemScope(ctx, "test assertions")
			db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(checkCtx, true)
			var applied []string
			s.Require().NoError(db.Raw(
				`SELECT name FROM migrations WHERE applied_at IS NOT NULL ORDER BY name`,
			).Scan(&applied).Error)
			for _, want := range sqlMigrationNames(t, dir) {
				s.Contains(strings.Join(applied, "\n"), want, "migration %s must be applied", want)
			}

			// 20260808_0026 adds candidate_profiles.emails; 20260808_0028
			// renames it out of the way. Its presence proves both ran.
			var emailsCol int
			s.Require().NoError(db.Raw(`SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'candidate_profiles'
				  AND column_name = 'legacy_emails_unmigrated'`).Scan(&emailsCol).Error)
			s.Equal(1, emailsCol, "20260808_0026 then 0028 must leave legacy_emails_unmigrated")

			// The private raw-text column and the CONCURRENTLY-built
			// how-to-apply backlog index exist, and the index is valid.
			var rawCol int
			s.Require().NoError(db.Raw(`SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'opportunities' AND column_name = 'description_raw'`).Scan(&rawCol).Error)
			s.Equal(1, rawCol, "opportunities.description_raw")
			var validIdx []bool
			s.Require().NoError(db.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
				WHERE c.relname = ?`, howtoapply.BacklogIndexName).Scan(&validIdx).Error)
			s.Equal([]bool{true}, validIdx, "the backlog index is built and valid")

			// Idempotent re-run (setup Job retried after success).
			s.Require().NoError(migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
		})
	}
}
