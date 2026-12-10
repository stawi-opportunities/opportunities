//go:build integration

package repository_test

import (
	"context"
	"path/filepath"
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

// monitorACL is the column and table ACLs of the two queues, to compare
// before and after a re-run.
func monitorACL(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	var acl []string
	require.NoError(t, db.Raw(`SELECT c.relname || ':' || COALESCE(c.relacl::text, '') || ':' ||
			COALESCE((SELECT string_agg(a.attname || '=' || a.attacl::text, ',' ORDER BY a.attname)
				FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attacl IS NOT NULL), '')
		FROM pg_class c
		WHERE c.relname IN ('job_ingest_queue', 'catalog_commands') AND c.relkind IN ('r', 'p')
		ORDER BY c.relname`).Scan(&acl).Error)
	require.Len(t, acl, 2)
	return acl
}

// The crawler's setup grants pg_monitor SELECT on the status column of the
// ingest queue and the catalog commands, and on no other column: the
// dead-item alerts count by status. A second setup run changes nothing.
func TestMigrate_MonitorRoleReadsQueueStatusOnly(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")
	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawler-migrate-monitor"), frame.WithConfig(&cfg), frame.WithDatastore())
	defer svc.Stop(ctx)
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	for _, table := range []string{"job_ingest_queue", "catalog_commands"} {
		var cols []string
		require.NoError(t, db.Raw(`SELECT column_name FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = ? ORDER BY column_name`, table).Scan(&cols).Error)
		require.Contains(t, cols, "status", table)
		require.Greater(t, len(cols), 1, table)
		for _, col := range cols {
			var ok bool
			require.NoError(t, db.Raw(`SELECT has_column_privilege('pg_monitor', ?, ?, 'SELECT')`, "public."+table, col).Scan(&ok).Error)
			require.Equal(t, col == "status", ok, "pg_monitor SELECT on %s.%s", table, col)
		}
		for _, priv := range []string{"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE"} {
			var ok bool
			require.NoError(t, db.Raw(`SELECT has_table_privilege('pg_monitor', ?, ?)`, "public."+table, priv).Scan(&ok).Error)
			require.False(t, ok, "pg_monitor %s on the whole of %s", priv, table)
		}
	}
	// The exporter's query shape: it runs as a member of pg_monitor.
	require.NoError(t, db.Exec(`CREATE ROLE monitor_probe NOLOGIN IN ROLE pg_monitor`).Error)
	defer db.Exec(`DROP ROLE IF EXISTS monitor_probe`) // before svc.Stop closes the pool
	require.NoError(t, db.Connection(func(tx *gorm.DB) error {
		defer tx.Session(&gorm.Session{NewDB: true}).Exec(`RESET ROLE`)
		require.NoError(t, tx.Exec(`SET ROLE monitor_probe`).Error)
		var n int64
		require.NoError(t, tx.Raw(`SELECT count(*) FROM job_ingest_queue WHERE status = 'dead'`).Scan(&n).Error)
		require.NoError(t, tx.Raw(`SELECT count(*) FROM catalog_commands WHERE status = 'dead'`).Scan(&n).Error)
		require.ErrorContains(t, tx.Exec(`SELECT id FROM job_ingest_queue`).Error, "42501")
		return nil
	}))

	before := monitorACL(t, db)
	for _, acl := range before {
		require.Contains(t, acl, "status={pg_monitor=r/", "the column grant is recorded: %s", acl)
	}
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	require.Equal(t, before, monitorACL(t, db), "a second setup run is a no-op")
}

// A setup role that may not grant on the queues logs a warning and the
// setup goes on.
func TestApplyMonitorGrants_InsufficientPrivilegeIsAWarning(t *testing.T) {
	ctx := context.Background()
	t.Setenv(setupmode.LegacyMigrateEnv, "true")
	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	setupmode.PromoteLegacyMigrate(&cfg)
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawler-migrate-monitor-denied"), frame.WithConfig(&cfg), frame.WithDatastore())
	defer svc.Stop(ctx)
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, false)
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	require.NoError(t, db.Exec(`REVOKE SELECT (status) ON job_ingest_queue, catalog_commands FROM pg_monitor`).Error)
	cases := []struct {
		name  string
		grant string // what the setup role holds on the queues
	}{
		// No privilege at all: the GRANT fails with 42501.
		{"no privilege", ""},
		// A privilege without the grant option: the GRANT only warns.
		{"select without grant option", `GRANT SELECT ON job_ingest_queue, catalog_commands TO not_owner`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Exec(`CREATE ROLE not_owner NOLOGIN`).Error)
			t.Cleanup(func() {
				db.Exec(`REVOKE ALL ON job_ingest_queue, catalog_commands FROM not_owner`)
				db.Exec(`DROP ROLE IF EXISTS not_owner`)
			})
			if tc.grant != "" {
				require.NoError(t, db.Exec(tc.grant).Error)
			}
			require.NoError(t, db.Connection(func(tx *gorm.DB) error {
				defer tx.Session(&gorm.Session{NewDB: true}).Exec(`RESET ROLE`)
				require.NoError(t, tx.Exec(`SET ROLE not_owner`).Error)
				granted, err := repository.ApplyMonitorGrantsDB(ctx, tx.Session(&gorm.Session{NewDB: true}))
				require.False(t, granted, "the setup reports the grant did not take")
				return err
			}))
			var ok bool
			require.NoError(t, db.Raw(`SELECT has_column_privilege('pg_monitor', 'public.job_ingest_queue', 'status', 'SELECT')`).Scan(&ok).Error)
			require.False(t, ok, "nothing granted")
		})
	}
}
