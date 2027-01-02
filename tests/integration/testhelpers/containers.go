//go:build integration

// Package testhelpers provides shared testcontainer setup helpers for
// the stawi-opportunities/opportunities integration test suite.
//
// Each helper starts a real container via testcontainers-go and returns
// the connection string / client so the test can wire services.
// All helpers call t.Cleanup to stop the container when the test ends.
package testhelpers

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	framepool "github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	tcwait "github.com/testcontainers/testcontainers-go/wait"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/savedjobs"
	"github.com/stawi-opportunities/opportunities/pkg/scamguarantee"
	"github.com/stawi-opportunities/opportunities/pkg/transparency"
	"github.com/stawi-opportunities/opportunities/pkg/whatsappbot"
)

const minioImage = "cgr.dev/chainguard/minio@sha256:b288eaa709ba2f799a39e9a8ceda71a08fabf90109b12c90badba9afff29485c"

// MinIOContainer starts a MinIO server and returns its S3-compatible endpoint URL.
// Uses: testcontainers-go/modules/minio (already in go.mod).
func MinIOContainer(t *testing.T, ctx context.Context) (endpoint, accessKey, secretKey string) {
	t.Helper()
	// minio/minio is no longer published on Docker Hub; the Chainguard
	// image is (pinned, as the platform files service tests pin it).
	mc, err := tcminio.Run(ctx, minioImage)
	require.NoError(t, err, "start minio container")
	t.Cleanup(func() { _ = mc.Terminate(ctx) })

	ep, err := mc.ConnectionString(ctx)
	require.NoError(t, err, "minio connection string")
	return ep, "minioadmin", "minioadmin"
}

// NATSContainer starts a NATS server with JetStream enabled and returns
// its NATS connection URL (nats://host:port).
func NATSContainer(t *testing.T, ctx context.Context) string {
	t.Helper()
	req := testcontainers.ContainerRequest{
		Image:        "nats:2.10-alpine",
		Cmd:          []string{"-js"},
		ExposedPorts: []string{"4222/tcp"},
		WaitingFor:   tcwait.ForListeningPort("4222/tcp").WithStartupTimeout(30 * time.Second),
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	require.NoError(t, err, "start nats container")
	t.Cleanup(func() { _ = c.Terminate(ctx) })

	host, err := c.Host(ctx)
	require.NoError(t, err)
	port, err := c.MappedPort(ctx, "4222")
	require.NoError(t, err)
	return fmt.Sprintf("nats://%s:%s", host, port.Port())
}

// ValkeyContainer starts a Valkey server and returns its Redis-compatible
// connection URL (redis://host:port).
func ValkeyContainer(t *testing.T, ctx context.Context) string {
	t.Helper()
	req := testcontainers.ContainerRequest{
		Image:        "valkey/valkey:7.2-alpine",
		ExposedPorts: []string{"6379/tcp"},
		WaitingFor:   tcwait.ForListeningPort("6379/tcp").WithStartupTimeout(30 * time.Second),
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	require.NoError(t, err, "start valkey container")
	t.Cleanup(func() { _ = c.Terminate(ctx) })

	host, err := c.Host(ctx)
	require.NoError(t, err)
	port, err := c.MappedPort(ctx, "6379")
	require.NoError(t, err)
	return fmt.Sprintf("redis://%s:%s", host, port.Port())
}

// PostgresContainerNoMigrate boots PostgreSQL 16 + pgvector and returns a
// *sql.DB served by a Frame pool, without applying any migrations. Historical capability
// migrations soft-fail their CREATE EXTENSION timescaledb on plain PostgreSQL
// and the 20260831 removal migrations are a no-op without the extension, so
// the plain pgvector image replays the full history cleanly; the schema needs
// only the vector extension (embedding columns + HNSW indexes).
// Full-text uses search_tsv (lakebase_text path); lakebase_bm25 is not on this
// image so API ranking falls back to ts_rank. pg_search is not used.
//
// Use this when you need to interleave database setup steps (e.g., creating stub tables
// before running migrations). The container is torn down via t.Cleanup.
func PostgresContainerNoMigrate(t *testing.T, ctx context.Context) *sql.DB {
	t.Helper()
	return OpenFramePool(t, ctx, PostgresDSN(t, ctx))
}

// OpenFramePool wraps dsn in a Frame pool and returns its *sql.DB, closed on
// test cleanup. The vector extension is created if missing. The pool keeps
// its physical connections when database/sql drops them, so a test that
// changes per-database settings (ALTER DATABASE ... SET) opens a second pool
// on the same dsn to get sessions that start with them.
func OpenFramePool(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	// Every statement goes through a Frame pool, as in production: pgx simple
	// protocol and Frame's per-transaction tenancy binding. A plain sql.Open
	// connection uses typed prepared statements and hides encoding failures
	// (e.g. a Go map bound for a jsonb column) that only show up in Frame.
	fp := framepool.NewPool(ctx, framepool.WithConnection(dsn, false))
	require.NoError(t, fp.AddConnection(ctx, framepool.WithConnection(dsn, false)))
	db, err := fp.DB(ctx, false).DB()
	require.NoError(t, err)
	t.Cleanup(func() { fp.Close(ctx) })

	require.Eventually(t, func() bool { return db.PingContext(ctx) == nil },
		60*time.Second, 250*time.Millisecond, "postgres ping")
	// The product models carry pgvector columns, so AutoMigrate of them needs
	// the type first, as the matching setup migrate creates it (migrate.Run).
	_, err = db.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS vector`)
	require.NoError(t, err)

	return db
}

// PostgresDSN boots an empty PostgreSQL 16 + pgvector container (see
// PostgresContainerNoMigrate) and returns its connection string. Use it when
// the code under test opens its own connections (e.g. a Frame datastore
// running the production migrate path). The container is torn down via
// t.Cleanup.
func PostgresDSN(t *testing.T, ctx context.Context) string {
	t.Helper()
	if shared.enabled.Load() {
		return sharedDatabase(t, ctx, "")
	}
	return startPostgresContainer(t, ctx)
}

func startPostgresContainer(t *testing.T, ctx context.Context) string {
	t.Helper()

	c, dsn, err := runPostgresContainer(ctx)
	require.NoError(t, err, "start postgres container")
	t.Cleanup(func() { _ = c.Terminate(ctx) })
	return dsn
}

func runPostgresContainer(ctx context.Context) (testcontainers.Container, string, error) {
	req := testcontainers.ContainerRequest{
		Image:        "pgvector/pgvector:pg16",
		ExposedPorts: []string{"5432/tcp"},
		Env: map[string]string{
			"POSTGRES_USER":     "test",
			"POSTGRES_PASSWORD": "test",
			"POSTGRES_DB":       "opportunities_test",
		},
		WaitingFor: tcwait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).
			WithStartupTimeout(90 * time.Second),
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		return nil, "", err
	}
	host, err := c.Host(ctx)
	if err != nil {
		_ = c.Terminate(ctx)
		return nil, "", err
	}
	port, err := c.MappedPort(ctx, "5432/tcp")
	if err != nil {
		_ = c.Terminate(ctx)
		return nil, "", err
	}
	return c, fmt.Sprintf("postgres://test:test@%s:%s/opportunities_test?sslmode=disable",
		host, port.Port()), nil
}

// ApplyCapabilitySQLDir applies every *.sql file in the given directory in
// numeric order. These files are limited to PostgreSQL capabilities GORM cannot
// express; ordinary table shape is created by AutoMigrate.
func ApplyCapabilitySQLDir(t *testing.T, ctx context.Context, db *sql.DB, dir string) {
	t.Helper()
	require.NoError(t, applyCapabilitySQLDir(ctx, db, dir))
}

func applyCapabilitySQLDir(ctx context.Context, db *sql.DB, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read migrations dir %s: %w", dir, err)
	}

	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)

	for _, name := range files {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		if _, err = db.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

// ApplyGreenfieldSchema mirrors the production setup Jobs: the gorm models
// build every table, column and index (pgvector HNSW, search_tsv, partial
// indexes), then the capability SQL adds the append-only triggers and the
// crawl_signals view.
func ApplyGreenfieldSchema(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, applyGreenfield(ctx, g, db))
}

func applyGreenfield(ctx context.Context, g *gorm.DB, db *sql.DB) error {
	models := []any{
		&domain.Source{},
		&domain.CrawlJob{},
		&repository.SourceRecipe{},
		&repository.SeedRetirement{},
		&domain.Company{},
		&domain.CrawlRun{},
		&jobqueue.QueueRecord{},
		&jobqueue.OpportunityRecord{},
		&jobqueue.OpportunityIdentityRecord{},
		&jobqueue.OpportunityDedupeKeyRecord{},
		&jobqueue.OpportunityListingKeyRecord{},
		&jobqueue.OpportunitySourceRecord{},
		&jobqueue.EmployerListingRecord{},
		&jobqueue.SourceSweepRecord{},
		&postreview.NoticeRecord{},
		&jobqueue.IngestEventRecord{},
		&jobqueue.CatalogCommandRecord{},
		&jobqueue.ClosedSourceParkRecord{},
		&jobqueue.UnobservedListingRecord{},
		&domain.CandidateProfile{},
		&domain.CandidateApplication{},
		&domain.OpportunityFlag{},
		&crawlsettings.Setting{},
		&crawlsettings.EffectiveReport{},
		&adminaudit.Entry{},
		&optout.Entry{},
		&dataguard.Record{},
	}
	models = append(models, frontier.Schema()...)
	models = append(models, matching.Schema()...)
	models = append(models, applications.Schema()...)
	models = append(models, applyengine.Schema()...)
	models = append(models, savedjobs.Schema()...)
	models = append(models, billing.Schema()...)
	models = append(models, candidatestore.Schema()...)
	models = append(models, whatsappbot.Schema()...)
	models = append(models, portfolio.Schema()...)
	models = append(models, emailinsight.Schema()...)
	models = append(models, hirestories.Schema()...)
	models = append(models, catalogfix.Schema()...)
	models = append(models, moderation.Schema()...)
	models = append(models, scamguarantee.Schema()...)
	models = append(models, transparency.Schema()...)
	if err := g.AutoMigrate(models...); err != nil {
		return err
	}
	// The matching setup Job's held_at trigger (gorm cannot express it).
	if err := jobqueue.EnsureHeldAt(g); err != nil {
		return err
	}

	root := repoRoot()
	for _, app := range []string{"crawler", "matching"} {
		if err := applyCapabilitySQLDir(ctx, db, filepath.Join(root, "apps", app, "migrations", "0001")); err != nil {
			return err
		}
	}
	return nil
}

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// PostgresContainer boots PostgreSQL 16 + pgvector (see
// PostgresContainerNoMigrate for the image choice) and applies the greenfield
// GORM + capability schema — the end state is plain PostgreSQL + pgvector.
// Returns a *sql.DB connected to the freshly migrated database.
//
// Use this in any integration suite that needs a clean DB with the
// project's schema applied. The container is torn down via t.Cleanup.
func PostgresContainer(t *testing.T, ctx context.Context) *sql.DB {
	t.Helper()
	if shared.enabled.Load() {
		return OpenFramePool(t, ctx, sharedDatabase(t, ctx, schemaTemplate))
	}
	db := PostgresContainerNoMigrate(t, ctx)
	ApplyGreenfieldSchema(t, ctx, db)
	return db
}
