//go:build integration

package repository_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pitabwire/frame/v3"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/setupmode"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// TestMigrate_FreshCrawlDatabaseViaLegacyFlag runs the crawler's real
// migrate path (Frame datastore, legacy DO_DATABASE_MIGRATE as deployed)
// against an empty PostgreSQL: the models build the schema and the one
// capability SQL file (several statements) applies on the migration pool.
func TestMigrate_FreshCrawlDatabaseViaLegacyFlag(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")

	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("crawler-migrate-test"),
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)

	// The deployment provisions the api's own role before the setup Job runs.
	require.NoError(t, svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false).
		Exec(`CREATE ROLE opportunities_api_crawl NOLOGIN`).Error)
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, true)
	var pending int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM migrations WHERE applied_at IS NULL`).Scan(&pending).Error)
	require.Zero(t, pending, "every crawl capability migration must apply")
	var applied int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM migrations WHERE applied_at IS NOT NULL`).Scan(&applied).Error)
	require.EqualValues(t, 5, applied, "every crawl capability SQL file must be recorded")

	// M-D: the api's role may write the crawl plane, but only insert and read
	// the audit log; it owns nothing (cannot drop the guard trigger).
	priv := func(table, p string) bool {
		var ok bool
		require.NoError(t, db.Raw(`SELECT has_table_privilege('opportunities_api_crawl', ?, ?)`, table, p).Scan(&ok).Error)
		return ok
	}
	require.True(t, priv("admin_audit_log", "INSERT"))
	require.True(t, priv("admin_audit_log", "SELECT"))
	require.False(t, priv("admin_audit_log", "UPDATE"))
	require.False(t, priv("admin_audit_log", "DELETE"))
	require.False(t, priv("admin_audit_log", "TRUNCATE"))
	require.True(t, priv("sources", "UPDATE"))
	require.True(t, priv("crawl_settings", "INSERT"))
	require.False(t, priv("crawl_settings_effective", "INSERT"))
	var owner string
	require.NoError(t, db.Raw(`SELECT tableowner FROM pg_tables WHERE tablename = 'admin_audit_log'`).Scan(&owner).Error)
	require.NotEqual(t, "opportunities_api_crawl", owner)

	// admin_audit_log is append-only: rows go in, never change or go away.
	require.NoError(t, db.Exec(`INSERT INTO admin_audit_log (id, actor_id, action, resource_type) VALUES ('a1', 'p1', 'x', 'setting')`).Error)
	require.ErrorContains(t, db.Exec(`UPDATE admin_audit_log SET actor_id = 'p2' WHERE id = 'a1'`).Error, "append-only")
	require.ErrorContains(t, db.Exec(`DELETE FROM admin_audit_log WHERE id = 'a1'`).Error, "append-only")
	require.ErrorContains(t, db.Exec(`TRUNCATE admin_audit_log`).Error, "append-only")

	// catalog_commands takes reconcile_source with its cutoff (F26).
	require.NoError(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at)
		VALUES ('cmd-fresh', 'reconcile_source', 's1', now())`).Error)
	require.Error(t, db.Exec(`INSERT INTO catalog_commands (id, kind, source_id) VALUES ('cmd-bad', 'bogus', 's1')`).Error)

	// The reconcile's ingest index comes from the QueueRecord model.
	require.Equal(t, []bool{true}, indexValidity(t, db, "idx_job_ingest_queue_source_run_open"))
}

func indexValidity(t *testing.T, db *gorm.DB, name string) []bool {
	t.Helper()
	var v []bool
	require.NoError(t, db.Raw(`SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid WHERE c.relname = ?`, name).Scan(&v).Error)
	return v
}

// M1: the api role's grants are applied on every setup run, so a role the
// deployment creates after a setup run is granted by the next one.
func TestMigrate_GrantsARoleCreatedAfterSetup(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")
	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawler-migrate-regrant"), frame.WithConfig(&cfg), frame.WithDatastore())
	defer svc.Stop(ctx)
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	require.NoError(t, db.Exec(`CREATE ROLE opportunities_api_crawl NOLOGIN`).Error)
	var ok bool
	require.NoError(t, db.Raw(`SELECT has_table_privilege('opportunities_api_crawl', 'closed_source_parks', 'SELECT')`).Scan(&ok).Error)
	require.False(t, ok, "no grants before the next setup run")

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	for _, c := range []struct{ table, priv string }{
		{"closed_source_parks", "SELECT"}, {"closed_source_parks", "UPDATE"},
		{"sources", "UPDATE"}, {"admin_audit_log", "INSERT"},
	} {
		require.NoError(t, db.Raw(`SELECT has_table_privilege('opportunities_api_crawl', ?, ?)`, c.table, c.priv).Scan(&ok).Error)
		require.True(t, ok, "%s %s after the next setup run", c.priv, c.table)
	}
	require.NoError(t, db.Raw(`SELECT has_table_privilege('opportunities_api_crawl', 'admin_audit_log', 'UPDATE')`).Scan(&ok).Error)
	require.False(t, ok)
}

// ApplyAPIRoleGrants owns the role's privileges: a privilege granted by hand
// outside its list is revoked at the next setup run, and the role ends with
// exactly APIRoleGrants on every relation of the crawl schema.
func TestMigrate_APIRoleHoldsExactlyItsGrants(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")
	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawler-migrate-exact"), frame.WithConfig(&cfg), frame.WithDatastore())
	defer svc.Stop(ctx)
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)

	require.NoError(t, db.Exec(`CREATE ROLE opportunities_api_crawl NOLOGIN`).Error)
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	// Drift: privileges outside the list, granted by hand.
	require.NoError(t, db.Exec(`CREATE SEQUENCE drift_seq`).Error)
	require.NoError(t, db.Exec(`CREATE FUNCTION drift_fn() RETURNS int LANGUAGE sql AS 'SELECT 1'`).Error)
	// A procedure (prokind 'p') must be revoked as a PROCEDURE: REVOKE ... ON
	// FUNCTION fails on it with 42809, which once broke setup in production.
	require.NoError(t, db.Exec(`CREATE PROCEDURE drift_proc(n int, payload jsonb) LANGUAGE sql AS 'SELECT 1'`).Error)
	for _, q := range []string{
		`GRANT TRUNCATE, REFERENCES, TRIGGER ON sources TO opportunities_api_crawl`,
		`GRANT UPDATE, DELETE ON crawl_jobs TO opportunities_api_crawl`,
		`GRANT UPDATE, DELETE, TRUNCATE ON admin_audit_log TO opportunities_api_crawl`,
		`GRANT SELECT ON seed_retirements TO opportunities_api_crawl`,
		`GRANT SELECT (id) ON migrations TO opportunities_api_crawl`,
		`GRANT USAGE, SELECT ON SEQUENCE drift_seq TO opportunities_api_crawl`,
		`GRANT EXECUTE ON FUNCTION drift_fn() TO opportunities_api_crawl`,
		`GRANT EXECUTE ON PROCEDURE drift_proc(int, jsonb) TO opportunities_api_crawl`,
		`GRANT CREATE ON SCHEMA public TO opportunities_api_crawl`,
		`GRANT CREATE ON DATABASE ` + currentDatabase(t, db) + ` TO opportunities_api_crawl`,
	} {
		require.NoError(t, db.Exec(q).Error, q)
	}

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	var got []struct {
		Rel  string
		Priv string
	}
	require.NoError(t, db.Raw(`
		SELECT c.relname AS rel, p AS priv
		  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace,
		       unnest(array['SELECT','INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER']) p
		 WHERE n.nspname = 'public' AND c.relkind IN ('r','p','v','m','f')
		   AND has_table_privilege('opportunities_api_crawl', c.oid, p)
		 ORDER BY 1, 2`).Scan(&got).Error)
	gotMap := map[string][]string{}
	for _, g := range got {
		gotMap[g.Rel] = append(gotMap[g.Rel], g.Priv)
	}
	want := repository.APIRoleGrants()
	for t2 := range want {
		slices.Sort(want[t2])
	}
	require.Equal(t, want, gotMap, "the role holds exactly its grants")

	var colPrivs int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM information_schema.column_privileges WHERE grantee = 'opportunities_api_crawl' AND table_name = 'migrations'`).Scan(&colPrivs).Error)
	require.Zero(t, colPrivs, "column privileges outside the list are revoked")
	for _, c := range []struct{ q, what string }{
		{`SELECT has_sequence_privilege('opportunities_api_crawl', 'drift_seq', 'USAGE')`, "sequence USAGE"},
		{`SELECT coalesce(array_to_string(proacl, ','), '') LIKE '%opportunities_api_crawl=%' FROM pg_proc WHERE proname = 'drift_fn'`, "function EXECUTE"},
		{`SELECT coalesce(array_to_string(proacl, ','), '') LIKE '%opportunities_api_crawl=%' FROM pg_proc WHERE proname = 'drift_proc'`, "procedure EXECUTE"},
		{`SELECT has_schema_privilege('opportunities_api_crawl', 'public', 'CREATE')`, "schema CREATE"},
		{`SELECT has_database_privilege('opportunities_api_crawl', current_database(), 'CREATE')`, "database CREATE"},
	} {
		var held bool
		require.NoError(t, db.Raw(c.q).Scan(&held).Error)
		require.False(t, held, c.what+" outside the list is revoked")
	}
	var usage bool
	require.NoError(t, db.Raw(`SELECT has_schema_privilege('opportunities_api_crawl', 'public', 'USAGE')`).Scan(&usage).Error)
	require.True(t, usage)
}

func currentDatabase(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var name string
	require.NoError(t, db.Raw(`SELECT quote_ident(current_database())`).Scan(&name).Error)
	return name
}
