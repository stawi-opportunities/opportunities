//go:build integration

package v1

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type stubBatch struct {
	texts [][]string
	err   error
}

func (s *stubBatch) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	s.texts = append(s.texts, texts)
	if s.err != nil {
		return nil, s.err
	}
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = axis(7)
	}
	return out, nil
}

// Seeker vectors from the E5 "query:" era are rebuilt from the current
// profile without touching embedded_at (matches stay current); candidates
// without a profile are marked, and an outage changes nothing.
func TestCandidateReembed_RebuildsOldSeekerVectors(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	index := matching.NewIndexStore(db)
	for _, id := range []string{"withprofile", "noprofile", "current"} {
		require.NoError(t, index.Upsert(ctx, matching.CandidateIndex{CandidateID: id, Embedding: axis(0), MinScore: 0.45,
			Kinds: []string{"job"}, Enabled: true}))
	}
	_, err := db.ExecContext(ctx, `UPDATE candidate_match_indexes SET embedding_version = 2 WHERE candidate_id = 'current'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE candidate_match_indexes SET embedded_at = '2026-11-01' WHERE candidate_id = 'withprofile'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, current_title, seniority) VALUES ('withprofile', 'ICU Nurse', 'Senior')`)
	require.NoError(t, err)

	down := &stubBatch{err: errors.New("embed: failed after 4 attempts: status 503")}
	r := &CandidateReembedder{DB: db, Index: index, Embedder: down}
	_, err = r.Step(ctx)
	require.Error(t, err, "an outage aborts the tick")

	emb := &stubBatch{}
	r.Embedder = emb
	n, err := r.Step(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Len(t, emb.texts, 1)
	require.Contains(t, emb.texts[0][0], matching.SeekerQueryInstruction)

	var version int
	var embeddedAt string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT embedding_version, embedded_at::date::text FROM candidate_match_indexes
		WHERE candidate_id = 'withprofile'`).Scan(&version, &embeddedAt))
	require.Equal(t, matching.CandidateEmbedVersion, version)
	require.Equal(t, "2026-11-01", embeddedAt, "the format change keeps the current matches current")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT embedding_version FROM candidate_match_indexes WHERE candidate_id = 'noprofile'`).Scan(&version))
	require.Equal(t, -1, version)

	left, err := index.StaleCandidateVectors(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, left)
}
