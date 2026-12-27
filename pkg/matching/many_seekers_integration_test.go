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

// With many seekers and the planner left to choose, a new job finds its
// nearest seekers through the vector index instead of comparing them all; one
// that few seekers want still finds every one of them.
func TestFanOutKNN_ManySeekersPlan(t *testing.T) {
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
	const seekers, rare = 6000, 60
	exec(`INSERT INTO candidate_match_indexes (candidate_id, kinds, rerank_text, embedding)
		SELECT 'c'||i, CASE WHEN i % 100 = 0 THEN '{scholarship}' ELSE '{job}' END::text[], repeat('cook ', 100),
		       (SELECT array_agg((random() + 0.2)::real) FROM generate_series(1, 1024) g WHERE i > 0)::vector
		FROM generate_series(1, $1::int) i`, seekers)
	exec(`ANALYZE candidate_match_indexes`)

	stat := func(q string) (n int64) {
		t.Helper()
		exec(`SELECT pg_stat_force_next_flush()`)
		require.NoError(t, db.QueryRowContext(ctx, q).Scan(&n))
		return n
	}
	const (
		vectorScans = `SELECT idx_scan FROM pg_stat_user_indexes WHERE indexrelname = 'candidate_match_indexes_embedding_hnsw'`
		rowsScanned = `SELECT seq_tup_read FROM pg_stat_user_tables WHERE relname = 'candidate_match_indexes'`
	)
	vec := make([]float32, 1024)
	for i := range vec {
		vec[i] = 0.5 + float32(i%7)*0.05
	}
	knn := matching.NewKNN(db)
	fanOut := func(kind string, limit int) []matching.CandidateHit {
		t.Helper()
		hits, err := knn.FanOutKNN(ctx, matching.FanOutKNNParams{OppEmbedding: vec, OppKind: kind, Limit: limit})
		require.NoError(t, err)
		return hits
	}

	scans, read := stat(vectorScans), stat(rowsScanned)
	require.Len(t, fanOut("job", 100), 100)
	require.Equal(t, scans+1, stat(vectorScans), "a job for many seekers uses the vector index")
	require.Equal(t, read, stat(rowsScanned))
	require.Len(t, fanOut("scholarship", 500), rare)
	require.Equal(t, scans+1, stat(vectorScans), "one for few seekers compares those few")

	var cost string
	require.NoError(t, db.QueryRowContext(ctx, `SHOW cpu_operator_cost`).Scan(&cost))
	require.Equal(t, "0.0025", cost, "the setting ends with the search")
}
