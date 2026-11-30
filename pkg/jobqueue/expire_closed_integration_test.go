//go:build integration

package jobqueue_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

func (d *dualDB) setWaiting(t *testing.T, id, state string, since time.Time) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`UPDATE sources SET waiting_state = ?, waiting_since = ? WHERE id = ?`, state, since, id).Error)
}

// A source robots.txt or its terms closed to the crawler keeps its listings
// for ClosedGrace after the wait began; then the listings last seen before
// it go (all of them if need be: no fraction breaker), MaxRows per sweep. A
// paused source is left alone: the owner keeps the paused terms-forbidden
// boards' listings until their deadlines.
func TestExpireStale_ClosedSourcesAfterGrace(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()

	d.addSource(t, "closed", domain.SourceActive)
	d.observe(t, "closed", "a", "c-a", now.Add(-40*day))
	d.observe(t, "closed", "b", "c-b", now.Add(-30*day))
	d.observe(t, "closed", "c", "c-c", now.Add(-25*day))
	d.setWaiting(t, "closed", "robots_disallowed", now.Add(-20*day))

	d.addSource(t, "in-grace", domain.SourceActive)
	d.observe(t, "in-grace", "d", "c-d", now.Add(-20*day))
	d.setWaiting(t, "in-grace", "terms_forbidden", now.Add(-10*day))

	d.addSource(t, "paused-board", domain.SourcePaused)
	d.observe(t, "paused-board", "e", "c-e", now.Add(-40*day))
	d.setWaiting(t, "paused-board", "terms_forbidden", now.Add(-30*day))

	d.addSource(t, "pending-auth", domain.SourceActive)
	d.observe(t, "pending-auth", "f", "c-f", now.Add(-40*day))
	d.setWaiting(t, "pending-auth", "authorization_pending", now.Add(-30*day))

	// MaxRows 2: the closed source's three listings go over two sweeps,
	// oldest first, though all three are 100% of its board.
	p := jobqueue.ExpiryPolicy{MaxRows: 2, ClosedGrace: 14 * day}
	got := d.expire(t, p)
	require.EqualValues(t, 2, got["closed"].Expired)
	for c, want := range map[string]bool{"c-a": true, "c-b": true, "c-c": false} {
		h, _ := d.hidden(t, c)
		require.Equal(t, want, h, c)
	}
	got = d.expire(t, p)
	require.EqualValues(t, 1, got["closed"].Expired)
	h, _ := d.hidden(t, "c-c")
	require.True(t, h)

	for _, c := range []string{"c-d", "c-e", "c-f"} {
		h, _ := d.hidden(t, c)
		require.False(t, h, "%s: in grace, paused, or only awaiting authorisation", c)
	}
}
