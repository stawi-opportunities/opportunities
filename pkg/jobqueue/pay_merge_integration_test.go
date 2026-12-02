//go:build integration

package jobqueue_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// The source that owns a listing corrects its pay: a figure misread once
// (a phone number taken for pay) does not stick for good, and a sighting
// that states no pay keeps the stored one.
func TestComplete_OwnerReplacesStoredPay(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "own", domain.SourceActive)
	pay := func(external string, lo, hi float64) {
		t.Helper()
		item := d.enqueueAndClaim(t, "own", "hk-pay", external)
		_, err := d.store.Complete(d.ctx, item, jobqueue.Canonical{
			CandidateID: "canon-pay", HardKey: "hk-pay", Kind: "job", SourceID: "own",
			ExternalID: "ad-1", Title: "Cook", ApplyURL: "https://x.test/ad-1", Currency: "KES",
			AmountMin: lo, AmountMax: hi, SeenAt: time.Now().UTC(), Attributes: map[string]any{},
		})
		require.NoError(t, err)
	}
	stored := func() (float64, float64) {
		t.Helper()
		var row struct{ AmountMin, AmountMax *float64 }
		require.NoError(t, d.product.Raw(`SELECT amount_min, amount_max FROM opportunities WHERE canonical_id='canon-pay'`).Scan(&row).Error)
		var lo, hi float64
		if row.AmountMin != nil {
			lo = *row.AmountMin
		}
		if row.AmountMax != nil {
			hi = *row.AmountMax
		}
		return lo, hi
	}

	pay("a", 712345678, 712345678)
	pay("b", 15000, 20000)
	lo, hi := stored()
	require.InDelta(t, 15000.0, lo, 1e-9, "the owner's fresh figure replaces a wrong high one")
	require.InDelta(t, 20000.0, hi, 1e-9)

	pay("c", 0, 0)
	lo, hi = stored()
	require.InDelta(t, 15000.0, lo, 1e-9, "a sighting without pay keeps the stored pay")
	require.InDelta(t, 20000.0, hi, 1e-9)

	// The owner states only a minimum still under the stored maximum: the
	// maximum stays.
	pay("e", 18000, 0)
	lo, hi = stored()
	require.InDelta(t, 18000.0, lo, 1e-9)
	require.InDelta(t, 20000.0, hi, 1e-9, "a maximum at or above the new minimum stays")

	// The owner now states only a minimum above the old maximum: the old
	// maximum is cleared, never left with min > max.
	pay("d", 30000, 0)
	lo, hi = stored()
	require.InDelta(t, 30000.0, lo, 1e-9)
	require.Zero(t, hi, "no stale maximum below the new minimum")
}

// Pay the listing's destination supplied (attributes.destination: the
// board apply URL it read and fields.salary = "destination") is kept when
// the owning board sends the same apply URL with different pay.
func TestComplete_DestinationLockedPayIgnoresOwnerSighting(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "own", domain.SourceActive)
	pay := func(external string, lo, hi float64) {
		t.Helper()
		item := d.enqueueAndClaim(t, "own", "hk-dest", external)
		_, err := d.store.Complete(d.ctx, item, jobqueue.Canonical{
			CandidateID: "canon-dest", HardKey: "hk-dest", Kind: "job", SourceID: "own",
			ExternalID: "ad-9", Title: "Cook", ApplyURL: "https://x.test/ad-9", Currency: "KES",
			AmountMin: lo, AmountMax: hi, SeenAt: time.Now().UTC(), Attributes: map[string]any{},
		})
		require.NoError(t, err)
	}
	pay("a", 15000, 20000)
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET attributes = attributes || '{"destination":{"listing_urls":["https://x.test/ad-9"],"fields":{"salary":"destination"}}}'::jsonb
		WHERE canonical_id='canon-dest'`).Error)

	pay("b", 50000, 60000)
	var row struct{ AmountMin, AmountMax float64 }
	require.NoError(t, d.product.Raw(`SELECT amount_min, amount_max FROM opportunities WHERE canonical_id='canon-dest'`).Scan(&row).Error)
	require.InDelta(t, 15000.0, row.AmountMin, 1e-9, "the destination's pay is kept")
	require.InDelta(t, 20000.0, row.AmountMax, 1e-9)
}
