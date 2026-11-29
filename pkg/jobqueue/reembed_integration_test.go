//go:build integration

package jobqueue_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

func TestStaleEmbeddings_ReturnsLiveListingsBelowTheCurrentVersion(t *testing.T) {
	d := newDualDB(t)
	exec := func(q string, args ...any) { require.NoError(t, d.product.Exec(q, args...).Error) }
	vec := "[" + "1" + repeatComma0(1023) + "]"
	exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, embedding, embedding_version, issuing_entity, description)
		VALUES ('old', 'old', 'job', 'Nurse', 'https://x/1', ?::vector, 1, 'Aga Khan', '<p>ICU</p>'),
		       ('none', 'none', 'job', 'Driver', 'https://x/2', NULL, 0, NULL, NULL),
		       ('fresh', 'fresh', 'job', 'Accountant', 'https://x/3', ?::vector, ?, NULL, NULL),
		       ('hidden', 'hidden', 'job', 'Hidden', 'https://x/4', NULL, 0, NULL, NULL)`, vec, vec, extraction.DocumentEmbedVersion)
	exec(`UPDATE opportunities SET hidden = true WHERE canonical_id = 'hidden'`)

	rows, err := d.store.StaleEmbeddings(d.ctx, 10)
	require.NoError(t, err)
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.CanonicalID)
	}
	require.Equal(t, []string{"none", "old"}, ids, "oldest version first; current and hidden rows skipped")
	require.Equal(t, "Aga Khan", rows[1].IssuingEntity)

	newVec := make([]float32, 1024)
	newVec[1] = 1
	require.NoError(t, d.store.SetEmbeddingVersioned(d.ctx, "old", newVec))
	// A row the live handler already brought up to date is not overwritten.
	require.NoError(t, d.store.SetEmbeddingVersioned(d.ctx, "fresh", newVec))
	var oldV, freshV int
	var freshFirst float64
	require.NoError(t, d.product.Raw(`SELECT embedding_version FROM opportunities WHERE canonical_id='old'`).Scan(&oldV).Error)
	require.NoError(t, d.product.Raw(`SELECT embedding_version, (embedding::real[])[1] FROM opportunities WHERE canonical_id='fresh'`).Row().Scan(&freshV, &freshFirst))
	require.Equal(t, extraction.DocumentEmbedVersion, oldV)
	require.InDelta(t, 1.0, freshFirst, 1e-6)

	// The live embed path stamps the current version.
	require.NoError(t, d.store.SetEmbedding(d.ctx, "none", newVec, ""))
	rows, err = d.store.StaleEmbeddings(d.ctx, 10)
	require.NoError(t, err)
	require.Empty(t, rows)
}

func repeatComma0(n int) string {
	b := make([]byte, 0, n*2)
	for i := 0; i < n; i++ {
		b = append(b, ',', '0')
	}
	return string(b)
}

func TestReembed_FailedRowsAreLeftAndOneReplicaRuns(t *testing.T) {
	d := newDualDB(t)
	require.NoError(t, d.product.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url)
		VALUES ('bad', 'bad', 'job', 'Bad', 'https://x/b'), ('good', 'good', 'job', 'Good', 'https://x/g')`).Error)
	for i := 0; i < jobqueue.ReembedMaxAttempts; i++ {
		require.NoError(t, d.store.FailEmbedding(d.ctx, "bad"))
	}
	rows, err := d.store.StaleEmbeddings(d.ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "good", rows[0].CanonicalID, "a row that kept failing no longer blocks the head")

	inner := false
	ran, err := d.store.WithReembedLock(d.ctx, func() error {
		var innerErr error
		inner, innerErr = d.store.WithReembedLock(d.ctx, func() error { return nil })
		return innerErr
	})
	require.NoError(t, err)
	require.True(t, ran)
	require.False(t, inner, "a second replica skips while the first holds the lock")
	ran, err = d.store.WithReembedLock(d.ctx, func() error { return nil })
	require.NoError(t, err)
	require.True(t, ran, "the lock is released with its transaction")
}
