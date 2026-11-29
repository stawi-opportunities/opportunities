package howtoapply_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
)

// TargetDBSuite runs against a real Postgres with two databases shaped like
// the split deployment: the crawl DB has no opportunities table, the product
// DB has it.
type TargetDBSuite struct {
	suite.Suite
	container *tcpostgres.PostgresContainer
	crawl     *sql.DB
	product   *sql.DB
}

func TestTargetDBSuite(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)
	suite.Run(t, new(TargetDBSuite))
}

func (s *TargetDBSuite) SetupSuite() {
	ctx := context.Background()
	c, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("crawl"),
		tcpostgres.WithUsername("test"),
		tcpostgres.WithPassword("test"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(90*time.Second)),
	)
	s.Require().NoError(err)
	s.container = c

	crawlDSN, err := c.ConnectionString(ctx, "sslmode=disable")
	s.Require().NoError(err)
	s.crawl, err = sql.Open("pgx", crawlDSN)
	s.Require().NoError(err)
	_, err = s.crawl.ExecContext(ctx, `CREATE TABLE crawl_runs (id text primary key)`)
	s.Require().NoError(err)
	_, err = s.crawl.ExecContext(ctx, `CREATE DATABASE product`)
	s.Require().NoError(err)

	host, err := c.Host(ctx)
	s.Require().NoError(err)
	port, err := c.MappedPort(ctx, "5432/tcp")
	s.Require().NoError(err)
	s.product, err = sql.Open("pgx", "postgres://test:test@"+host+":"+port.Port()+"/product?sslmode=disable")
	s.Require().NoError(err)
	_, err = s.product.ExecContext(ctx, `
CREATE TABLE opportunities (
  canonical_id text primary key, slug text, kind text, title text, description text,
  attributes jsonb, hidden boolean default false, status text default 'active',
  first_seen_at timestamptz default now(), updated_at timestamptz)`)
	s.Require().NoError(err)
	_, err = s.product.ExecContext(ctx, `
INSERT INTO opportunities (canonical_id, slug, kind, title, description)
VALUES ('c1', 'backend-engineer', 'job', 'Backend Engineer', repeat('Build services. ', 20))`)
	s.Require().NoError(err)
}

func (s *TargetDBSuite) TearDownSuite() {
	if s.crawl != nil {
		_ = s.crawl.Close()
	}
	if s.product != nil {
		_ = s.product.Close()
	}
	if s.container != nil {
		_ = s.container.Terminate(context.Background())
	}
}

func (s *TargetDBSuite) TestResolveTargetDB() {
	ctx := context.Background()
	tests := []struct {
		name    string
		product *sql.DB
		crawl   *sql.DB
		want    *sql.DB
		wantErr string
	}{
		{name: "product DB configured", product: s.product, crawl: s.crawl, want: s.product},
		{name: "split mode without product DB", crawl: s.crawl, wantErr: "PRODUCT_DATABASE_URL"},
		{name: "single-DB mode uses the crawl handle when it holds opportunities", crawl: s.product, want: s.product},
		{name: "product DB lacking the table", product: s.crawl, wantErr: "opportunities"},
		{name: "no database at all", wantErr: "database"},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			got, err := howtoapply.ResolveTargetDB(ctx, tc.product, tc.crawl)
			if tc.wantErr != "" {
				s.Require().ErrorContains(err, tc.wantErr)
				s.Require().Nil(got)
				return
			}
			s.Require().NoError(err)
			s.Require().Same(tc.want, got)
		})
	}
}

func (s *TargetDBSuite) TestRunReadsAndWritesTheProductDB() {
	ctx := context.Background()
	db, err := howtoapply.ResolveTargetDB(ctx, s.product, s.crawl)
	s.Require().NoError(err)
	// Setup (matching migrate, or the CLI) owns the columns; Run never alters.
	s.Require().NoError(howtoapply.EnsureColumn(ctx, db))

	res, err := howtoapply.Run(ctx, db, stubPeeler{}, howtoapply.BackfillOptions{Limit: 5})

	s.Require().NoError(err)
	s.Require().Equal(1, res.Scanned)
	s.Require().Equal(1, res.Peeled)
	var how string
	s.Require().NoError(s.product.QueryRowContext(ctx,
		`SELECT how_to_apply FROM opportunities WHERE canonical_id='c1'`).Scan(&how))
	require.Equal(s.T(), "Email jobs@example.test", how)
}

type stubPeeler struct{}

func (stubPeeler) PeelHowToApply(_ context.Context, _, _, description string) (string, string, error) {
	return description, "Email jobs@example.test", nil
}
