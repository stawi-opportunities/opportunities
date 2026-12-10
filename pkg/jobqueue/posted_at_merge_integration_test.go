//go:build integration

package jobqueue_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// A posting date the merge clamped (the source said a future date) is no
// real date: it never moves a stored date forward, so a listing whose board
// keeps saying 2027 does not look freshly posted on every crawl. It still
// replaces a stored future date, and a real date replaces as before.
func TestComplete_ClampedPostedAtNeverMovesForward(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "own", domain.SourceActive)
	merge := func(external string, posted time.Time, clamped bool) {
		t.Helper()
		item := d.enqueueAndClaim(t, "own", "hk-posted", external)
		_, err := d.store.Complete(d.ctx, item, jobqueue.Canonical{
			CandidateID: "canon-posted", HardKey: "hk-posted", Kind: "job", SourceID: "own",
			ExternalID: "ad-1", Title: "Housemaid", ApplyURL: "https://x.test/ad-1",
			PostedAt: &posted, PostedAtClamped: clamped, SeenAt: time.Now().UTC(), Attributes: map[string]any{},
		})
		require.NoError(t, err)
	}
	stored := func() time.Time {
		t.Helper()
		var p time.Time
		require.NoError(t, d.product.Raw(`SELECT posted_at FROM opportunities WHERE canonical_id='canon-posted'`).Scan(&p).Error)
		return p.UTC()
	}

	first := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	merge("a", first, true)
	require.True(t, first.Equal(stored()), "a new listing takes the clamped date")

	merge("b", first.AddDate(0, 0, 5), true)
	require.True(t, first.Equal(stored()), "a later clamped date does not move it forward")

	// A stored future date (written before ingest clamped) is replaced.
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET posted_at = '2027-11-30T00:00:00Z' WHERE canonical_id='canon-posted'`).Error)
	merge("c", first.AddDate(0, 0, 6), true)
	require.True(t, first.AddDate(0, 0, 6).Equal(stored()), "a stored future date gives way to the clamped one")

	real := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	merge("d", real, false)
	require.True(t, real.Equal(stored()), "a real date replaces as before")
}

// A clamped date that does not move the stored one leaves the embedding
// current: a board that keeps saying a future date is not re-embedded and
// re-fanned-out every day, and the merge reports the stored date for the
// embed job.
func TestCompleteIngest_ClampedPostedAtKeepsEmbeddingCurrent(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "own", domain.SourceActive)
	day1 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	merge := func(external string, posted time.Time) jobqueue.CompleteResult {
		t.Helper()
		item := d.enqueueAndClaim(t, "own", "hk-embed-posted", external)
		res, err := d.store.CompleteIngest(d.ctx, item, jobqueue.Canonical{
			CandidateID: "canon-embed-posted", HardKey: "hk-embed-posted", Kind: "job", SourceID: "own",
			ExternalID: "ad-1", Title: "Housemaid", ApplyURL: "https://x.test/ad-1",
			PostedAt: &posted, PostedAtClamped: true, SeenAt: time.Now().UTC(),
			Attributes: map[string]any{"content_hash": "same-content"},
		})
		require.NoError(t, err)
		return res
	}

	res := merge("a", day1)
	require.False(t, res.EmbeddingCurrent, "a new listing is embedded")
	require.NotNil(t, res.PostedAt)
	require.True(t, day1.Equal(*res.PostedAt))
	key := jobqueue.FreshnessKey(jobqueue.Canonical{Kind: "job", PostedAt: res.PostedAt,
		Attributes: map[string]any{"content_hash": "same-content"}})
	vec := make([]float32, 1024)
	vec[0] = 1
	require.NoError(t, d.store.SetEmbedding(d.ctx, res.CanonicalID, vec, key))

	res = merge("b", day1.AddDate(0, 0, 1))
	require.True(t, res.EmbeddingCurrent, "the next day's clamped date changes nothing embedded")
	require.NotNil(t, res.PostedAt)
	require.True(t, day1.Equal(*res.PostedAt), "the embed job carries the stored date, got %s", res.PostedAt)
}
