//go:build integration

package testhelpers

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// schemaTemplate asks sharedDatabase for a database cloned from a template
// that already carries the greenfield schema, so PostgresContainer does not
// replay AutoMigrate per test.
const schemaTemplate = "schema"

// sharedPG is the one PostgreSQL container a test binary shares when its
// TestMain opts in through RunMain. Each test still gets its own freshly
// created database, so tests stay isolated and may run in parallel.
type sharedPG struct {
	enabled atomic.Bool

	startOnce sync.Once
	container testcontainers.Container
	adminDSN  string
	startErr  error

	tmplOnce sync.Once
	tmplErr  error

	seq atomic.Int64
}

var shared sharedPG

// RunMain runs a package's tests with a single shared PostgreSQL container.
// Use it from TestMain:
//
//	func TestMain(m *testing.M) { os.Exit(testhelpers.RunMain(m)) }
//
// PostgresDSN, PostgresContainerNoMigrate and PostgresContainer then hand
// every test its own database on that container instead of starting one
// container per call. The container starts lazily on first use and is
// terminated when the tests finish.
func RunMain(m *testing.M) int {
	shared.enabled.Store(true)
	code := m.Run()
	if shared.container != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = shared.container.Terminate(ctx)
	}
	return code
}

func (s *sharedPG) admin(ctx context.Context) (string, error) {
	s.startOnce.Do(func() {
		s.container, s.adminDSN, s.startErr = runPostgresContainer(ctx)
	})
	return s.adminDSN, s.startErr
}

// sharedDatabase creates a new database on the shared container and returns
// its DSN, dropping it when the test ends. With template == schemaTemplate
// the database is cloned from the migrated schema template.
func sharedDatabase(t *testing.T, ctx context.Context, template string) string {
	t.Helper()
	adminDSN, err := shared.admin(ctx)
	require.NoError(t, err, "start shared postgres container")

	admin, err := sql.Open("pgx", adminDSN)
	require.NoError(t, err)
	defer func() { _ = admin.Close() }()
	require.Eventually(t, func() bool { return admin.PingContext(ctx) == nil },
		60*time.Second, 250*time.Millisecond, "postgres ping")

	tmplName := ""
	if template == schemaTemplate {
		shared.tmplOnce.Do(func() { shared.tmplErr = buildSchemaTemplate(ctx, admin, adminDSN) })
		require.NoError(t, shared.tmplErr, "build schema template")
		tmplName = "tmpl_schema"
	}

	name := fmt.Sprintf("t_%d_%d", os.Getpid(), shared.seq.Add(1))
	stmt := fmt.Sprintf(`CREATE DATABASE %q`, name)
	if tmplName != "" {
		stmt += fmt.Sprintf(` TEMPLATE %q`, tmplName)
	}
	_, err = admin.ExecContext(ctx, stmt)
	require.NoError(t, err, "create database")

	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := sql.Open("pgx", adminDSN)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.ExecContext(c, fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, name))
	})
	return withDatabase(adminDSN, name)
}

func buildSchemaTemplate(ctx context.Context, admin *sql.DB, adminDSN string) error {
	const name = "tmpl_schema"
	if _, err := admin.ExecContext(ctx, `CREATE DATABASE `+name); err != nil {
		return err
	}
	dsn := withDatabase(adminDSN, name)
	fp := pool.NewPool(ctx, pool.WithConnection(dsn, false))
	if err := fp.AddConnection(ctx, pool.WithConnection(dsn, false)); err != nil {
		return err
	}
	db, err := fp.DB(ctx, false).DB()
	if err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS vector`); err != nil {
		fp.Close(ctx)
		return err
	}
	// ApplyGreenfieldSchema needs a *testing.T only for require; run it on a
	// shim that records failure as an error.
	err = applySchemaNoT(ctx, db)
	// CREATE DATABASE ... TEMPLATE needs the template to have no sessions.
	fp.Close(ctx)
	return err
}

func applySchemaNoT(ctx context.Context, db *sql.DB) (err error) {
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	if err != nil {
		return err
	}
	return applyGreenfield(ctx, g, db)
}

func withDatabase(dsn, name string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = "/" + name
	return u.String()
}
