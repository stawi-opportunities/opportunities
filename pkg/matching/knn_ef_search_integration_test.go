//go:build integration

package matching_test

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// An HNSW index scan yields at most hnsw.ef_search rows (default 40): a
// semantic recall of 100 must still return 100 neighbours when the planner
// uses the index, as it does on a large catalogue.
func TestReverseKNN_IndexScanReturnsTheFullRecall(t *testing.T) {
	db, ctx := setupStoreDB(t)
	now := time.Now().UTC()
	for i := 0; i < 150; i++ {
		v := make([]float32, 1024)
		// Pseudo-random vectors leaning towards the first axis.
		x := uint32(i*2654435761 + 1)
		for d := range v {
			x ^= x << 13
			x ^= x >> 17
			x ^= x << 5
			v[d] = float32(x%2000)/1000 - 1
		}
		v[0] += 20
		_, err := db.ExecContext(ctx, `
			INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, embedding, first_seen_at)
			VALUES ($1::varchar(20), $1::text, 'job', $1::text, 'https://example.test/' || $1::text, 'active', false, $2::vector, $3)`,
			fmt.Sprintf("ef%03d", i), vectorLiteralFor(v), now)
		require.NoError(t, err)
	}
	// Make every new connection prefer the HNSW index, as a large table would.
	_, err := db.ExecContext(ctx, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET enable_seqscan = off', current_database()); END $$`)
	require.NoError(t, err)
	db.SetMaxIdleConns(0) // drop pooled connections so the setting applies
	db.SetMaxIdleConns(2)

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
	require.NoError(t, rows.Close())
	require.Contains(t, plan, "opportunities_embedding_hnsw", "the test must exercise the index scan")

	// Control: a plain index scan stops at the default ef_search.
	rows, err = db.QueryContext(ctx, q, vectorLiteralFor(unitVec(1024, 0)))
	require.NoError(t, err)
	plain := 0
	for rows.Next() {
		plain++
	}
	require.NoError(t, rows.Close())
	require.Less(t, plain, 100, "without ef_search the index scan returns about 40 rows")

	hits, err := matching.NewKNN(db).ReverseKNN(ctx, matching.ReverseKNNParams{
		CandidateEmbedding: unitVec(1024, 0), Kinds: []string{"job"},
		Since: now.Add(-time.Hour), Limit: 100, MaxDistance: -1,
	})
	require.NoError(t, err)
	require.Len(t, hits, 100)
	for i := 1; i < len(hits); i++ {
		require.False(t, math.IsNaN(hits[i].Distance))
	}
}
