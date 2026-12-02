//go:build integration

package candidatestore_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
)

type stubEmbedder struct {
	vec  []float32
	err  error
	last string
}

func (s *stubEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	s.last = text
	return s.vec, s.err
}

func TestSeekerForMatch_EmbedsTheCurrentProfile(t *testing.T) {
	db, ctx := setupDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, current_title, seniority, preferred_locations)
		VALUES ('cand_sk1', 'ICU Nurse', 'Senior', 'Nairobi, Kenya')`)
	require.NoError(t, err)
	stored := []float32{9, 9}

	emb := &stubEmbedder{vec: []float32{1, 2}}
	seeker, vec := candidatestore.SeekerForMatch(ctx, db, emb, stored, "missing", "cand_sk1")
	require.NotNil(t, seeker)
	require.Equal(t, "KE", seeker.HomeCountry)
	require.Equal(t, []float32{1, 2}, vec, "the profile query vector replaces the stored one")
	require.Contains(t, emb.last, "ICU Nurse (senior)")

	seeker, vec = candidatestore.SeekerForMatch(ctx, db, &stubEmbedder{err: errors.New("down")}, stored, "cand_sk1")
	require.NotNil(t, seeker, "rules still apply when the embedder is down")
	require.Equal(t, stored, vec)

	seeker, vec = candidatestore.SeekerForMatch(ctx, db, emb, stored, "nobody")
	require.Nil(t, seeker)
	require.Equal(t, stored, vec)
}
