//go:build integration

package jobqueue_test

import (
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

func (d *dualDB) setWaiting(t *testing.T, id, state string, since time.Time) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`UPDATE sources SET waiting_state = ?, waiting_since = ? WHERE id = ?`, state, since, id).Error)
}

func (d *dualDB) closedRun(t *testing.T, source, outcome string, startedAt time.Time) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`INSERT INTO crawl_runs (id, source_id, status, started_at, jobs_found, completed_at, truncated)
		VALUES (?, ?, 'completed', ?, 0, ?, ?)`, xid.New().String(), source, startedAt, startedAt.Add(time.Minute), outcome).Error)
}

// A source closed by robots.txt or its terms past the grace period, whose
// latest crawl in the last 48h was that same closed outcome, is parked with
// what a takedown would hide; nothing is hidden. In grace, paused, only
// awaiting authorisation, or with a stale wait (no recent closed run):
// neither parked nor hidden. An operator release takes the listings down.
func TestExpireStale_ClosedSourcesAreParkedNotTakenDown(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()

	d.addSource(t, "closed", domain.SourceActive)
	d.observe(t, "closed", "a", "c-a", now.Add(-40*day))
	d.observe(t, "closed", "b", "c-b", now.Add(-30*day))
	d.setWaiting(t, "closed", "robots_disallowed", now.Add(-20*day))
	d.closedRun(t, "closed", "robots_disallowed", now.Add(-6*time.Hour))

	d.addSource(t, "stale-wait", domain.SourceActive)
	d.observe(t, "stale-wait", "s", "c-s", now.Add(-40*day))
	d.setWaiting(t, "stale-wait", "robots_disallowed", now.Add(-20*day))
	d.closedRun(t, "stale-wait", "robots_disallowed", now.Add(-5*day)) // nothing recent

	d.addSource(t, "reopened", domain.SourceActive)
	d.observe(t, "reopened", "r", "c-r", now.Add(-40*day))
	d.setWaiting(t, "reopened", "robots_disallowed", now.Add(-20*day))
	d.closedRun(t, "reopened", "robots_disallowed", now.Add(-20*time.Hour))
	d.closedRun(t, "reopened", "detail_fetch", now.Add(-2*time.Hour)) // latest is another outcome

	d.addSource(t, "in-grace", domain.SourceActive)
	d.observe(t, "in-grace", "g", "c-g", now.Add(-20*day))
	d.setWaiting(t, "in-grace", "terms_forbidden", now.Add(-10*day))
	d.closedRun(t, "in-grace", "terms_forbidden", now.Add(-time.Hour))

	d.addSource(t, "paused-board", domain.SourcePaused)
	d.observe(t, "paused-board", "e", "c-e", now.Add(-40*day))
	d.setWaiting(t, "paused-board", "terms_forbidden", now.Add(-30*day))
	d.closedRun(t, "paused-board", "terms_forbidden", now.Add(-time.Hour))

	p := jobqueue.ExpiryPolicy{ClosedGrace: 14 * day}
	got := d.expire(t, p)
	require.True(t, got["closed"].Parked)
	require.True(t, got["closed"].Closed)
	require.EqualValues(t, 2, got["closed"].WouldExpire)
	require.Zero(t, got["closed"].Expired)
	for _, c := range []string{"c-a", "c-b", "c-s", "c-r", "c-g", "c-e"} {
		h, _ := d.hidden(t, c)
		require.False(t, h, "%s: nothing is hidden automatically", c)
	}
	parks, err := d.store.ListClosedSourceParks(d.ctx)
	require.NoError(t, err)
	require.Len(t, parks, 1)
	require.Equal(t, "closed", parks[0].SourceID)
	require.EqualValues(t, 2, parks[0].WouldHide)

	_, err = d.store.ReleaseClosedSource(d.ctx, "in-grace", "op@example.org", p, time.Now())
	require.ErrorIs(t, err, jobqueue.ErrNotParked)

	res, err := d.store.ReleaseClosedSource(d.ctx, "closed", "op@example.org", p, time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 2, res.Expired)
	h, _ := d.hidden(t, "c-a")
	require.True(t, h, "an operator release takes the listings down")
	parks, err = d.store.ListClosedSourceParks(d.ctx)
	require.NoError(t, err)
	require.Empty(t, parks)
}

// A source any of whose recent runs skipped unchanged entries (sitemap
// lastmod, crawl_runs.filtered) is exempt from MaxAge, whatever its latest
// run's truncation: the reviewer's probe is a latest run truncated by a
// detail fetch, a previous incremental run, and listings unchanged for 40
// days. A source with no filtered run is aged out as before.
func TestExpireStale_MaxAgeSkipsIncrementalSources(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, id := range []string{"incremental", "full"} {
		d.addSource(t, id, domain.SourceActive)
		d.observe(t, id, "old-"+id, "c-old-"+id, now.Add(-40*day))
	}
	run := func(source, truncated string, filtered bool, started time.Time) {
		require.NoError(t, d.crawl.Exec(`INSERT INTO crawl_runs (id, source_id, status, started_at, jobs_found, completed_at, truncated, filtered)
			VALUES (?, ?, 'completed', ?, 3, ?, ?, ?)`, xid.New().String(), source, started, started.Add(time.Minute), truncated, filtered).Error)
	}
	run("incremental", "incremental", true, now.Add(-3*day))
	run("incremental", "detail_fetch", false, now.Add(-time.Hour))
	d.crawlRun(t, "full", domain.CrawlRunCompleted, now.Add(-time.Hour), 3)

	got := d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 30 * day, MissedRuns: 5})
	require.Zero(t, got["incremental"].Expired)
	h, _ := d.hidden(t, "c-old-incremental")
	require.False(t, h, "an unchanged listing on an incremental board stays")
	h, _ = d.hidden(t, "c-old-full")
	require.True(t, h, "MaxAge still applies to a fully crawled board")
}
