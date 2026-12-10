//go:build integration

package jobqueue_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// sighting is one board observation for the retention tests.
type sighting struct {
	canonical, source string
	posted, deadline  *time.Time
	seenAt            time.Time
}

func (d *dualDB) sight(t *testing.T, s sighting) jobqueue.CompleteResult {
	t.Helper()
	if s.source == "" {
		s.source = "s1"
	}
	observations++
	external := s.canonical
	item := d.enqueueAndClaim(t, s.source, "hk-"+s.canonical, fmt.Sprintf("r%d", observations))
	res, err := d.store.CompleteIngest(d.ctx, item, jobqueue.Canonical{
		CandidateID: s.canonical, HardKey: "hk-" + s.canonical, Kind: "job", SourceID: s.source,
		ExternalID: external, Title: "Cook", ApplyURL: "https://x.test/" + external,
		PostedAt: s.posted, Deadline: s.deadline, SeenAt: s.seenAt, Attributes: map[string]any{},
	})
	require.NoError(t, err)
	return res
}

func (d *dualDB) listingStatus(t *testing.T, canonical string) string {
	t.Helper()
	var st string
	require.NoError(t, d.product.Raw(`SELECT status FROM opportunities WHERE canonical_id = ?`, canonical).Scan(&st).Error)
	return st
}

func at(t time.Time) *time.Time { return &t }

func TestRetention_IngestExpiresOldListingsAndKeepsReconfirmedOnes(t *testing.T) {
	d := newDualDB(t)
	d.store.WithRetention(jobqueue.DefaultRetentionPolicy())
	now := time.Now().UTC()

	cases := []struct {
		name string
		s    sighting
		want string
	}{
		{"a fresh posting is live", sighting{canonical: "fresh", posted: at(now.Add(-10 * day)), seenAt: now}, jobqueue.StatusActive},
		{"an old posting seen just now is re-confirmed live", sighting{canonical: "reconfirmed", posted: at(now.Add(-200 * day)), seenAt: now}, jobqueue.StatusActive},
		{"an old posting last seen weeks ago expires", sighting{canonical: "aged", posted: at(now.Add(-200 * day)), seenAt: now.Add(-20 * day)}, jobqueue.StatusExpired},
		{"a 2021 posting expires though its board still shows it", sighting{canonical: "y2021", posted: at(time.Date(2021, 1, 23, 0, 0, 0, 0, time.UTC)), seenAt: now}, jobqueue.StatusExpired},
		{"a deadline decides instead of age", sighting{canonical: "deadline", posted: at(now.Add(-900 * day)), deadline: at(now.Add(5 * day)), seenAt: now.Add(-20 * day)}, jobqueue.StatusActive},
		{"no posted date ages from first seen", sighting{canonical: "unposted", seenAt: now.Add(-130 * day)}, jobqueue.StatusExpired},
		{"an employer's own post keeps its lifecycle", sighting{canonical: "hire", source: jobqueue.EmployerSourceID, posted: at(now.Add(-900 * day)), seenAt: now.Add(-200 * day)}, jobqueue.StatusActive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := d.sight(t, tc.s)
			require.Equal(t, tc.want, d.listingStatus(t, tc.s.canonical))
			if tc.want == jobqueue.StatusExpired {
				require.True(t, res.Hidden, "an expired listing is neither embedded nor fanned out")
			}
		})
	}
}

func TestRetention_SightingWithFreshPostedDateRevives(t *testing.T) {
	d := newDualDB(t)
	d.store.WithRetention(jobqueue.DefaultRetentionPolicy())
	now := time.Now().UTC()

	d.sight(t, sighting{canonical: "c1", posted: at(now.Add(-400 * day)), seenAt: now})
	require.Equal(t, jobqueue.StatusExpired, d.listingStatus(t, "c1"))

	// The same posting again with its old date stays expired.
	d.sight(t, sighting{canonical: "c1", posted: at(now.Add(-400 * day)), seenAt: now})
	require.Equal(t, jobqueue.StatusExpired, d.listingStatus(t, "c1"))

	// Re-posted: the board's date is fresh, so the listing is live again.
	res := d.sight(t, sighting{canonical: "c1", posted: at(now.Add(-1 * day)), seenAt: now})
	require.Equal(t, jobqueue.StatusActive, d.listingStatus(t, "c1"))
	require.False(t, res.Hidden)
}

func TestRetention_ApplyExpiresListingsThatAgedWithoutSightings(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	// Ingested before the rule existed (no policy): all live.
	d.sight(t, sighting{canonical: "aged", posted: at(now.Add(-150 * day)), seenAt: now.Add(-30 * day)})
	d.sight(t, sighting{canonical: "ceiling", posted: at(now.Add(-500 * day)), seenAt: now})
	d.sight(t, sighting{canonical: "reconfirmed", posted: at(now.Add(-150 * day)), seenAt: now.Add(-2 * day)})
	d.sight(t, sighting{canonical: "fresh", posted: at(now.Add(-30 * day)), seenAt: now.Add(-30 * day)})
	for _, id := range []string{"aged", "ceiling", "reconfirmed", "fresh"} {
		require.Equal(t, jobqueue.StatusActive, d.listingStatus(t, id))
	}

	d.store.WithRetention(jobqueue.DefaultRetentionPolicy())
	res, err := d.store.ApplyRetention(d.ctx, now, 0)
	require.NoError(t, err)
	require.Equal(t, jobqueue.RetentionResult{Expired: 2}, res)
	require.Equal(t, jobqueue.StatusExpired, d.listingStatus(t, "aged"))
	require.Equal(t, jobqueue.StatusExpired, d.listingStatus(t, "ceiling"))
	require.Equal(t, jobqueue.StatusActive, d.listingStatus(t, "reconfirmed"))
	require.Equal(t, jobqueue.StatusActive, d.listingStatus(t, "fresh"))

	// Idempotent.
	res, err = d.store.ApplyRetention(d.ctx, now, 0)
	require.NoError(t, err)
	require.Equal(t, jobqueue.RetentionResult{}, res)

	// The fresh one ages past MaxAge with no sighting.
	res, err = d.store.ApplyRetention(d.ctx, now.Add(100*day), 0)
	require.NoError(t, err)
	require.EqualValues(t, 2, res.Expired, "fresh and reconfirmed have aged out by then")

	// Raising the limits revives what they no longer expire.
	d.store.WithRetention(jobqueue.RetentionPolicy{MaxAge: 1000 * day, ReconfirmWindow: 14 * day, Ceiling: 2000 * day})
	res, err = d.store.ApplyRetention(d.ctx, now, 0)
	require.NoError(t, err)
	require.EqualValues(t, 4, res.Revived)
	require.Zero(t, res.Expired)
}

func TestRetention_ApplyHonoursTheRowCap(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, id := range []string{"a", "b", "c"} {
		d.sight(t, sighting{canonical: id, posted: at(now.Add(-500 * day)), seenAt: now})
	}
	d.store.WithRetention(jobqueue.DefaultRetentionPolicy())
	res, err := d.store.ApplyRetention(d.ctx, now, 2)
	require.NoError(t, err)
	require.Equal(t, jobqueue.RetentionResult{Expired: 2, Capped: true}, res)
	res, err = d.store.ApplyRetention(d.ctx, now, 2)
	require.NoError(t, err)
	require.Equal(t, jobqueue.RetentionResult{Expired: 1}, res)
}

func TestRetention_DisabledPolicyChangesNothing(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.sight(t, sighting{canonical: "old", posted: at(now.Add(-5000 * day)), seenAt: now.Add(-400 * day)})
	res, err := d.store.ApplyRetention(d.ctx, now, 0)
	require.NoError(t, err)
	require.Equal(t, jobqueue.RetentionResult{}, res)
	require.Equal(t, jobqueue.StatusActive, d.listingStatus(t, "old"))
}
