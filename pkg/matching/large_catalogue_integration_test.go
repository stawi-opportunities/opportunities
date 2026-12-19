//go:build integration

package matching_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// On a catalogue big enough to matter, with the planner left to choose:
//   - a wide semantic search is served by the vector index, not by comparing
//     every listing;
//   - one narrowed to a rare kind finds every listing of it, which the vector
//     index would not;
//   - listing and counting one person's matches never reads the catalogue.
func TestLargeCatalogue_Plans(t *testing.T) {
	ctx := context.Background()
	dsn := testhelpers.PostgresDSN(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, testhelpers.OpenFramePool(t, ctx, dsn))
	// One session, so its counters can be reported before they are read.
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol // as production's pool
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err, q)
	}
	const listings, rare = 6000, 60
	exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, deadline, embedding)
		SELECT 'k'||i, 'k'||i, CASE WHEN i % 100 = 0 THEN 'tender' ELSE 'job' END, 'Role '||i, 'https://x.test/'||i, 'active', false,
		       CASE WHEN i % 100 <> 0 AND i % 3 = 0 THEN now() - interval '1 day' END,
		       (SELECT array_agg((random() + 0.2)::real) FROM generate_series(1, 1024) g WHERE i > 0)::vector
		FROM generate_series(1, $1::int) i`, listings)
	exec(`INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		SELECT 'm'||i, 'c'||(i % 2), 'k'||i, 'new', 0.9 FROM generate_series(1, $1::int) i`, listings)
	exec(`ANALYZE opportunities`)
	exec(`ANALYZE candidate_matches`)

	stat := func(q string) (n int64) {
		t.Helper()
		exec(`SELECT pg_stat_force_next_flush()`)
		require.NoError(t, db.QueryRowContext(ctx, q).Scan(&n))
		return n
	}
	const (
		vectorScans = `SELECT idx_scan FROM pg_stat_user_indexes WHERE indexrelname = 'opportunities_embedding_hnsw'`
		rowsScanned = `SELECT seq_tup_read FROM pg_stat_user_tables WHERE relname = 'opportunities'`
	)
	vec := make([]float32, 1024)
	for i := range vec {
		vec[i] = 0.5 + float32(i%7)*0.05
	}
	knn := matching.NewKNN(db)
	search := func(kind string, limit int) []matching.OppHit {
		t.Helper()
		hits, err := knn.ReverseKNN(ctx, matching.ReverseKNNParams{CandidateEmbedding: vec, Kinds: []string{kind}, Limit: limit})
		require.NoError(t, err)
		return hits
	}

	scans, read := stat(vectorScans), stat(rowsScanned)
	require.Len(t, search("job", 100), 100)
	require.Equal(t, scans+1, stat(vectorScans), "the wide search uses the vector index")
	require.Equal(t, read, stat(rowsScanned))
	require.Len(t, search("tender", 1000), rare)
	require.Equal(t, scans+1, stat(vectorScans), "the narrow search compares its few listings")

	s := matching.NewStore(db)
	read = stat(rowsScanned)
	page, err := s.ListByCandidate(ctx, matching.ListByCandidateParams{CandidateID: "c1", Limit: 200})
	require.NoError(t, err)
	queued, _, err := s.SubscriptionSummary(ctx, "c1", matching.ReadyFilter{})
	require.NoError(t, err)
	require.Len(t, page.Items, 200)
	require.Equal(t, 2000, queued, "3000 matches, a third of them closed")
	require.Equal(t, read, stat(rowsScanned), "the catalogue is not read for one person's matches")
}
