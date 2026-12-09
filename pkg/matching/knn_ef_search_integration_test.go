//go:build integration

package matching_test

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// An HNSW index scan without an iterative scan yields at most
// hnsw.ef_search rows (default 40): a semantic recall of 100 must still
// return 100 neighbours when the planner uses the index, as it does on a
// large catalogue. pgvector 1.0 turned iterative scans on by default
// (strict_order) where 0.8 left them off, so the database pins
// hnsw.iterative_scan = off: ReverseKNN must turn the iterative scan on
// itself rather than lean on the server's default, since a larger
// ef_search alone stops short once the WHERE filters drop rows.
func TestReverseKNN_IndexScanReturnsTheFullRecall(t *testing.T) {
	ctx := context.Background()
	dsn := testhelpers.PostgresDSN(t, ctx)
	setup := testhelpers.OpenFramePool(t, ctx, dsn)
	testhelpers.ApplyGreenfieldSchema(t, ctx, setup)
	now := time.Now().UTC()
	// 150 jobs, and 150 scholarships nearer the query that the kind filter
	// drops: ef_search alone (100 for a recall of 100) finds no jobs, so the
	// full recall needs the iterative scan too.
	for i := 0; i < 300; i++ {
		kind, lean := "job", float32(20)
		if i >= 150 {
			kind, lean = "scholarship", 40
		}
		v := make([]float32, 1024)
		// Pseudo-random vectors leaning towards the first axis.
		x := uint32(i*2654435761 + 1)
		for d := range v {
			x ^= x << 13
			x ^= x >> 17
			x ^= x << 5
			v[d] = float32(x%2000)/1000 - 1
		}
		v[0] += lean
		_, err := setup.ExecContext(ctx, `
			INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, embedding, first_seen_at)
			VALUES ($1::varchar(20), $1::text, $4::text, $1::text, 'https://example.test/' || $1::text, 'active', false, $2::vector, $3)`,
			fmt.Sprintf("ef%03d", i), vectorLiteralFor(v), now, kind)
		require.NoError(t, err)
	}
	// Sessions prefer the HNSW index, as on a large table, and stop an index
	// scan at ef_search, as pgvector 0.8 does by default.
	for _, set := range []string{"enable_seqscan = off", "hnsw.iterative_scan = off"} {
		_, err := setup.ExecContext(ctx, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET `+set+`', current_database()); END $$`)
		require.NoError(t, err, set)
	}
	// Database settings apply when a session starts, and the setup pool
	// keeps its sessions: a second pool starts new ones.
	db := testhelpers.OpenFramePool(t, ctx, dsn)
	var seqscan, iterative string
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT current_setting('enable_seqscan'), current_setting('hnsw.iterative_scan')`).Scan(&seqscan, &iterative))
	require.Equal(t, "off", seqscan, "the database setting must reach the session under test")
	require.Equal(t, "off", iterative, "the database setting must reach the session under test")

	const q = `SELECT canonical_id FROM opportunities
		WHERE embedding IS NOT NULL AND hidden = false AND status = 'active'
		ORDER BY embedding <=> $1::vector LIMIT 100`
	rows, err := db.QueryContext(ctx, "EXPLAIN "+q, vectorLiteralFor(unitVec(1024, 0)))
	require.NoError(t, err)
	plan := ""
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan += line + "\n"
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Contains(t, plan, "opportunities_embedding_hnsw", "the test must exercise the index scan")

	// Control: a plain, non-iterative index scan stops at the default ef_search.
	rows, err = db.QueryContext(ctx, q, vectorLiteralFor(unitVec(1024, 0)))
	require.NoError(t, err)
	plain := 0
	for rows.Next() {
		plain++
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Less(t, plain, 100, "without ef_search the index scan returns about 40 rows")

	hits, err := matching.NewKNN(db).ReverseKNN(ctx, matching.ReverseKNNParams{
		CandidateEmbedding: unitVec(1024, 0), Kinds: []string{"job"},
		Since: now.Add(-time.Hour), Limit: 100, MaxDistance: -1,
	})
	require.NoError(t, err)
	require.Len(t, hits, 100)
	for i := range hits {
		require.Equal(t, "job", hits[i].Kind)
		require.False(t, math.IsNaN(hits[i].Distance))
	}
}
