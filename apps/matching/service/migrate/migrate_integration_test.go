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
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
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
// mode, migrated by migrate.Run against an empty PostgreSQL. The models build
// the schema and the capability SQL file (several statements and a DO
// block) applies on the migration pool.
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

			// The private raw-text column and the how-to-apply backlog index
			// (both from the opportunities model) exist, and the index is valid.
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

// A database built before cross-source dedupe has a unique index on
// opportunity_identities.canonical_id (one hard key per canonical). The
// setup Job drops it, so several boards' postings can share a canonical.
func (s *MigrateSuite) TestRun_UpgradeAllowsSeveralHardKeysPerCanonical() {
	t := s.T()
	ctx := context.Background()
	dsn := testhelpers.PostgresDSN(t, ctx)

	var cfg candidatesconfig.CandidatesConfig
	cfg.DatabasePrimaryURL = []string{dsn}
	cfg.DatabaseMigrationPath = migrationsDir(t)
	cfg.DoSetup = true
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("matching-migrate-upgrade-test"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(migrate.SystemScope(ctx, "test"), false)

	// The schema as the previous release left it.
	s.Require().NoError(db.Exec(`CREATE TABLE opportunity_identities (hard_key text PRIMARY KEY,
		canonical_id varchar(20) NOT NULL, created_at timestamptz NOT NULL DEFAULT now())`).Error)
	s.Require().NoError(db.Exec(`CREATE UNIQUE INDEX idx_opportunity_identities_canonical_id ON opportunity_identities (canonical_id)`).Error)
	s.Require().NoError(db.Exec(`CREATE TABLE opportunities (canonical_id varchar(20) PRIMARY KEY,
		attributes jsonb NOT NULL DEFAULT '{}')`).Error)
	s.Require().NoError(db.Exec(`CREATE INDEX opportunities_peel_backlog_idx ON opportunities ((attributes->>'how_to_apply_peel'))`).Error)

	s.Require().NoError(migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	// Re-running the setup Job finds the index gone and changes nothing.
	s.Require().NoError(migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	s.Require().NoError(db.Exec(`INSERT INTO opportunity_identities (hard_key, canonical_id) VALUES ('a', 'c1'), ('b', 'c1')`).Error)
	var idx []string
	s.Require().NoError(db.Raw(`SELECT indexname FROM pg_indexes WHERE tablename = 'opportunity_identities' ORDER BY 1`).Scan(&idx).Error)
	s.Equal([]string{"opportunity_identities_canonical_idx", "opportunity_identities_pkey"}, idx)

	var peelIdx []string
	s.Require().NoError(db.Raw(`SELECT indexname FROM pg_indexes WHERE tablename = 'opportunities' AND indexname LIKE 'opportunities_peel_backlog%' ORDER BY 1`).Scan(&peelIdx).Error)
	s.Equal([]string{"opportunities_peel_backlog_v2_idx"}, peelIdx, "the superseded backlog index is dropped")
}

// opportunity_sources.source_url is added to an existing table under a lock
// timeout before AutoMigrate, and its (source_id, source_url) index is
// built CONCURRENTLY after it (gorm cannot); a build that failed half-way
// (an INVALID index) is dropped and rebuilt on the next run.
func (s *MigrateSuite) TestRun_SourceURLColumnAndConcurrentIndex() {
	t := s.T()
	ctx := context.Background()

	var cfg candidatesconfig.CandidatesConfig
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = migrationsDir(t)
	cfg.DoSetup = true
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("matching-migrate-source-url-test"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(migrate.SystemScope(ctx, "test"), false)

	valid := func() []bool {
		var v []bool
		s.Require().NoError(db.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
			WHERE c.relname = ?`, migrate.OpportunitySourcesSourceURLIndex).Scan(&v).Error)
		return v
	}

	// The table as the previous release left it: no source_url, no index.
	s.Require().NoError(db.Exec(`CREATE TABLE opportunities (canonical_id varchar(20) PRIMARY KEY)`).Error)
	s.Require().NoError(db.Exec(`CREATE TABLE opportunity_sources (canonical_id varchar(20) NOT NULL,
		source_id varchar(20) NOT NULL, external_id text NOT NULL DEFAULT '', apply_url text NOT NULL,
		PRIMARY KEY (canonical_id, source_id, external_id))`).Error)

	s.Require().NoError(migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	s.True(db.Migrator().HasColumn("opportunity_sources", "source_url"))
	s.Equal([]bool{true}, valid(), "the index is built and valid")

	// A concurrent build that failed leaves the index INVALID.
	s.Require().NoError(db.Exec(`UPDATE pg_index SET indisvalid = false WHERE indexrelid = ?::regclass`,
		migrate.OpportunitySourcesSourceURLIndex).Error)
	s.Equal([]bool{false}, valid())
	s.Require().NoError(migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	s.Equal([]bool{true}, valid(), "the invalid index is rebuilt")
}

// The setup Job builds the held-listing index and the post review outbox;
// the gauges' read uses the index, not a scan of the catalog.
func (s *MigrateSuite) TestRun_HeldQueueIndexServesTheGaugeRead() {
	t := s.T()
	ctx := context.Background()

	var cfg candidatesconfig.CandidatesConfig
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = migrationsDir(t)
	cfg.DoSetup = true
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("matching-migrate-held-index-test"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)
	s.Require().NoError(migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(migrate.SystemScope(ctx, "test"), false)

	s.True(db.Migrator().HasTable(&postreview.NoticeRecord{}))
	var valid []bool
	s.Require().NoError(db.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relname = ?`, jobqueue.HeldQueueIndex).Scan(&valid).Error)
	s.Equal([]bool{true}, valid)

	// 20k visible listings and a handful held.
	s.Require().NoError(db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, source_id, title, apply_url, hidden, hidden_reason)
		SELECT 'c' || g, 's' || g, 'job', CASE WHEN g % 2 = 0 THEN 'stawi-hire' ELSE 'board' END, 't', 'https://x.test',
			g % 4000 = 0, CASE WHEN g % 4000 = 0 THEN 'held: new poster review' END
		FROM generate_series(1, 20000) g`).Error)
	s.Require().NoError(db.Exec(`ANALYZE opportunities`).Error)

	stats, err := jobqueue.HeldQueueStats(ctx, db)
	s.Require().NoError(err)
	s.Require().Len(stats, 1)
	s.Equal(jobqueue.HeldQueuePosts, stats[0].Queue)
	s.Equal(int64(5), stats[0].Count)

	var plan []string
	s.Require().NoError(db.Raw(`EXPLAIN SELECT source_id IS NOT DISTINCT FROM 'stawi-hire' AS post, count(*), min(created_at)
		FROM opportunities WHERE hidden AND hidden_reason LIKE 'held:%' GROUP BY 1`).Scan(&plan).Error)
	joined := strings.Join(plan, "\n")
	t.Log(joined)
	s.Contains(joined, jobqueue.HeldQueueIndex, "the gauge read uses the partial index")
	s.NotContains(joined, "Seq Scan on opportunities")
}
