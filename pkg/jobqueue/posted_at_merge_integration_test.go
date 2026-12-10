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
