//go:build integration

// Package schema checks that the production migrate paths build the crawl and
// product schemas from the gorm models (plus the few capability SQL files),
// that the result matches the recorded schema, and that a re-run is a no-op.
package schema_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/pitabwire/frame/v3"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/migrate"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Set UPDATE_SCHEMA_GOLDEN=1 to rewrite testdata/*.schema from a fresh build.
const updateEnv = "UPDATE_SCHEMA_GOLDEN"

type plane struct {
	name    string
	migrate func(t *testing.T, ctx context.Context, dsn string) *gorm.DB
}

func planes() []plane {
	return []plane{
		{name: "crawl", migrate: migrateCrawl},
		{name: "product", migrate: migrateProduct},
	}
}

// migrateCrawl runs the crawler's setup migrate (repository.Migrate) and
// returns a handle on the migrated database.
func migrateCrawl(t *testing.T, ctx context.Context, dsn string) *gorm.DB {
	t.Helper()
	var cfg fconfig.ConfigurationDefault
	cfg.DatabasePrimaryURL = []string{dsn}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "crawler", "migrations", "0001")
	cfg.DoSetup = true
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("crawl-schema-test"),
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	return svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, true)
}

// migrateProduct runs the matching setup migrate (migrate.Run).
func migrateProduct(t *testing.T, ctx context.Context, dsn string) *gorm.DB {
	t.Helper()
	var cfg candidatesconfig.CandidatesConfig
	cfg.DatabasePrimaryURL = []string{dsn}
	cfg.DatabaseMigrationPath = filepath.Join("..", "..", "apps", "matching", "migrations", "0001")
	cfg.DoSetup = true
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("product-schema-test"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	require.NoError(t, migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))
	return svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(ctx, true)
}

// snapshot renders the schema of the public schema in a canonical, sorted
// form: Postgres prints index, constraint, trigger and default definitions
// itself, so two schemas compare equal exactly when they are equivalent.
// The migrations bookkeeping table is left out: its rows name the SQL files.
func snapshot(t *testing.T, db *gorm.DB) string {
	t.Helper()
	queries := []string{
		`SELECT 'ext ' || extname FROM pg_extension WHERE extname <> 'plpgsql'`,
		`SELECT 'col ' || c.relname || '.' || a.attname || ' ' || format_type(a.atttypid, a.atttypmod) ||
		        CASE WHEN a.attnotnull THEN ' not null' ELSE '' END ||
		        COALESCE(' default ' || pg_get_expr(d.adbin, d.adrelid), '')
		   FROM pg_attribute a
		   JOIN pg_class c ON c.oid = a.attrelid
		   JOIN pg_namespace n ON n.oid = c.relnamespace
		   LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		  WHERE n.nspname = 'public' AND c.relkind IN ('r', 'm', 'p')
		    AND a.attnum > 0 AND NOT a.attisdropped AND c.relname <> 'migrations'`,
		`SELECT 'idx ' || indexname || ' ' || indexdef FROM pg_indexes
		  WHERE schemaname = 'public' AND tablename <> 'migrations'`,
		`SELECT 'invalid-idx ' || c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		  JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND NOT i.indisvalid`,
		`SELECT 'con ' || cl.relname || ' ' || co.conname || ' ' || pg_get_constraintdef(co.oid)
		   FROM pg_constraint co JOIN pg_class cl ON cl.oid = co.conrelid
		   JOIN pg_namespace n ON n.oid = cl.relnamespace
		  WHERE n.nspname = 'public' AND cl.relname <> 'migrations'`,
		`SELECT 'trg ' || pg_get_triggerdef(tg.oid) FROM pg_trigger tg
		   JOIN pg_class c ON c.oid = tg.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		  WHERE n.nspname = 'public' AND NOT tg.tgisinternal`,
		`SELECT 'fn ' || p.proname || '(' || pg_get_function_identity_arguments(p.oid) || ') ' || md5(p.prosrc)
		   FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		   LEFT JOIN pg_depend dep ON dep.objid = p.oid AND dep.deptype = 'e'
		  WHERE n.nspname = 'public' AND dep.objid IS NULL`,
		`SELECT 'mv ' || matviewname || ' ' || md5(definition) FROM pg_matviews WHERE schemaname = 'public'`,
		`SELECT 'rls ' || c.relname || CASE WHEN c.relforcerowsecurity THEN ' force' ELSE '' END FROM pg_class c
		   JOIN pg_namespace n ON n.oid = c.relnamespace
		  WHERE n.nspname = 'public' AND c.relrowsecurity`,
		`SELECT 'pol ' || tablename || ' ' || policyname || ' ' || permissive || ' ' || cmd || ' ' || array_to_string(roles, ',') ||
		        ' USING ' || COALESCE(qual, '') || ' CHECK ' || COALESCE(with_check, '')
		   FROM pg_policies WHERE schemaname = 'public'`,
		`SELECT 'rel ' || c.relname || ' ' || array_to_string(c.reloptions, ',') FROM pg_class c
		   JOIN pg_namespace n ON n.oid = c.relnamespace
		  WHERE n.nspname = 'public' AND c.reloptions IS NOT NULL AND c.relkind IN ('r', 'm')`,
	}
	var lines []string
	for _, q := range queries {
		var rows []string
		require.NoError(t, db.Raw(q).Scan(&rows).Error, q)
		lines = append(lines, rows...)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

func goldenPath(name string) string { return filepath.Join("testdata", name+".schema") }

// A fresh database built by the production migrate path has the recorded
// schema: moving DDL into the models must not change it.
func TestFreshSchemaMatchesRecordedSchema(t *testing.T) {
	for _, p := range planes() {
		t.Run(p.name, func(t *testing.T) {
			ctx := context.Background()
			got := snapshot(t, p.migrate(t, ctx, testhelpers.PostgresDSN(t, ctx)))
			if os.Getenv(updateEnv) == "1" {
				require.NoError(t, os.WriteFile(goldenPath(p.name), []byte(got), 0o600))
				return
			}
			want, err := os.ReadFile(goldenPath(p.name))
			require.NoError(t, err)
			require.Equal(t, string(want), got)
		})
	}
}

// A second setup run against a migrated database (a retried or repeated
// setup Job) succeeds and changes nothing: the schema is the same and no
// table or index was rewritten or replaced (relfilenode and the pg_class
// row are unchanged).
//
// Known gorm behaviour, not checked here: the postgres migrator re-issues
// ALTER COLUMN ... SET DEFAULT on every run for columns whose default is a
// quoted non-string literal (jsonb '{}', text[] '{job}'), because it compares
// the tag text with the unquoted catalog value. That is a catalog-only change.
func TestMigrateTwiceIsANoOp(t *testing.T) {
	for _, p := range planes() {
		t.Run(p.name, func(t *testing.T) {
			ctx := context.Background()
			dsn := testhelpers.PostgresDSN(t, ctx)
			db := p.migrate(t, ctx, dsn)
			first, firstRels := snapshot(t, db), relations(t, db)
			db = p.migrate(t, ctx, dsn)
			require.Equal(t, first, snapshot(t, db))
			require.Equal(t, firstRels, relations(t, db))
		})
	}
}

// relations lists the public tables, indexes and materialized views with
// the xmin of their pg_class row and their relfilenode, so a rewrite, a
// re-created index or a table-level ALTER shows up.
func relations(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var rows []string
	require.NoError(t, db.Raw(`
SELECT c.relname || ' ' || c.xmin::text || ' ' || c.relfilenode::text
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'public' AND c.relname NOT LIKE 'migrations%' AND c.relkind IN ('r', 'i', 'm')
 ORDER BY 1`).Scan(&rows).Error)
	return strings.Join(rows, "\n")
}
