//go:build integration

package matching_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestIndexStore_UpsertAndGet(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewIndexStore(db)

	floor := 30000
	err := s.Upsert(ctx, matching.CandidateIndex{
		CandidateID:    "c1",
		Embedding:      unitVec(1024, 0),
		MinScore:       0.62,
		DailyCap:       25,
		WeeklyCap:      100,
		Kinds:          []string{"job", "scholarship"},
		Countries:      []string{"KE", "UG", "remote"},
		SalaryFloorUSD: &floor,
		RemoteOnly:     false,
		Enabled:        true,
	})
	require.NoError(t, err)

	got, err := s.Get(ctx, "c1")
	require.NoError(t, err)
	require.Equal(t, "c1", got.CandidateID)
	require.Equal(t, 1024, len(got.Embedding))
	require.InDelta(t, 0.62, got.MinScore, 1e-9)
	require.ElementsMatch(t, []string{"job", "scholarship"}, got.Kinds)
}

// Get returns the embedding_version Upsert stored, so a caller deciding
// whether a stored vector can be reused (placement's persona rebuild) sees
// an old-format vector as old.
func TestIndexStore_GetRoundTripsEmbeddingVersion(t *testing.T) {
	db, ctx := setupStoreDB(t)
	s := matching.NewIndexStore(db)
	for _, tc := range []struct {
		id      string
		version int
	}{
		{"v-current", matching.CandidateEmbedVersion},
		{"v-e5", 0},
		{"v-older", matching.CandidateEmbedVersion - 1},
	} {
		require.NoError(t, s.Upsert(ctx, matching.CandidateIndex{
			CandidateID: tc.id, Embedding: unitVec(1024, 1), MinScore: 0.5, Kinds: []string{"job"},
			Enabled: true, EmbeddingVersion: tc.version,
		}))
		got, err := s.Get(ctx, tc.id)
		require.NoError(t, err)
		require.Equal(t, tc.version, got.EmbeddingVersion, tc.id)
	}

	// A version written outside Upsert (the re-embed loop's markers) reads back too.
	_, err := db.ExecContext(ctx, `UPDATE candidate_match_indexes SET embedding_version = $2 WHERE candidate_id = $1`,
		"v-e5", matching.EmbedVersionPersonaQueued)
	require.NoError(t, err)
	got, err := s.Get(ctx, "v-e5")
	require.NoError(t, err)
	require.Equal(t, matching.EmbedVersionPersonaQueued, got.EmbeddingVersion)
}
