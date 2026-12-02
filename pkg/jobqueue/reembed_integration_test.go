//go:build integration

package jobqueue_test

import (
	"testing"
	"time"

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

	rows, err := d.store.ClaimStaleEmbeddings(d.ctx, 10, time.Minute)
	require.NoError(t, err)
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.CanonicalID)
	}
	require.ElementsMatch(t, []string{"none", "old"}, ids, "current and hidden rows skipped")
	for _, r := range rows {
		if r.CanonicalID == "old" {
			require.Equal(t, "Aga Khan", r.IssuingEntity)
		}
	}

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
	rows, err = d.store.ClaimStaleEmbeddings(d.ctx, 10, time.Minute)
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
	rows, err := d.store.ClaimStaleEmbeddings(d.ctx, 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "good", rows[0].CanonicalID, "a row that kept failing no longer blocks the head")

	// A leased row is not handed to another replica until its lease lapses.
	require.NoError(t, d.product.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url)
		VALUES ('other', 'other', 'job', 'Other', 'https://x/o')`).Error)
	again, err := d.store.ClaimStaleEmbeddings(d.ctx, 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, again, 1)
	require.Equal(t, "other", again[0].CanonicalID)
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET embedding_lease_until = now() - interval '1 second'`).Error)
	expired, err := d.store.ClaimStaleEmbeddings(d.ctx, 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, expired, 2, "lapsed leases are claimable again")
	n, err := d.store.CountStaleEmbeddings(d.ctx)
	require.NoError(t, err)
	require.Equal(t, int64(2), n, "the given-up row is not counted")
}
