//go:build integration

package jobqueue_test

import (
	"strings"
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

// A source the opt-out list closed past the grace period, whose latest crawl
// in the last 48h was that same closed outcome, is parked with what a
// takedown would hide; nothing is hidden. In grace, paused, with a stale
// wait (no recent closed run), or waiting under the robots.txt rule that no
// longer applies (robots_disallowed, from before 2026-12-09): neither parked
// nor hidden. An operator release takes the listings down.
func TestExpireStale_ClosedSourcesAreParkedNotTakenDown(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()

	d.addSource(t, "closed", domain.SourceActive)
	d.observe(t, "closed", "a", "c-a", now.Add(-40*day))
	d.observe(t, "closed", "b", "c-b", now.Add(-30*day))
	d.setWaiting(t, "closed", "opted_out", now.Add(-20*day))
	d.closedRun(t, "closed", "opted_out", now.Add(-6*time.Hour))

	d.addSource(t, "stale-wait", domain.SourceActive)
	d.observe(t, "stale-wait", "s", "c-s", now.Add(-40*day))
	d.setWaiting(t, "stale-wait", "opted_out", now.Add(-20*day))
	d.closedRun(t, "stale-wait", "opted_out", now.Add(-5*day)) // nothing recent

	d.addSource(t, "reopened", domain.SourceActive)
	d.observe(t, "reopened", "r", "c-r", now.Add(-40*day))
	d.setWaiting(t, "reopened", "opted_out", now.Add(-20*day))
	d.closedRun(t, "reopened", "opted_out", now.Add(-20*time.Hour))
	d.closedRun(t, "reopened", "detail_fetch", now.Add(-2*time.Hour)) // latest is another outcome

	d.addSource(t, "in-grace", domain.SourceActive)
	d.observe(t, "in-grace", "g", "c-g", now.Add(-20*day))
	d.setWaiting(t, "in-grace", "opted_out", now.Add(-10*day))
	d.closedRun(t, "in-grace", "opted_out", now.Add(-time.Hour))

	d.addSource(t, "paused-board", domain.SourcePaused)
	d.observe(t, "paused-board", "e", "c-e", now.Add(-40*day))
	d.setWaiting(t, "paused-board", "opted_out", now.Add(-30*day))
	d.closedRun(t, "paused-board", "opted_out", now.Add(-time.Hour))

	d.addSource(t, "legacy-robots", domain.SourceActive)
	d.observe(t, "legacy-robots", "l", "c-l", now.Add(-40*day))
	d.setWaiting(t, "legacy-robots", "robots_disallowed", now.Add(-20*day))
	d.closedRun(t, "legacy-robots", "robots_disallowed", now.Add(-6*time.Hour))

	p := jobqueue.ExpiryPolicy{ClosedGrace: 14 * day}
	got := d.expire(t, p)
	require.False(t, got["legacy-robots"].Parked, "robots.txt no longer closes a source")
	require.True(t, got["closed"].Parked)
	require.True(t, got["closed"].Closed)
	require.EqualValues(t, 2, got["closed"].WouldExpire)
	require.Zero(t, got["closed"].Expired)
	for _, c := range []string{"c-a", "c-b", "c-s", "c-r", "c-g", "c-e", "c-l"} {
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

// parkClosed sets up a closed source past grace with two stale listings and
// runs the sweep so it is parked.
func (d *dualDB) parkClosed(t *testing.T, id string, p jobqueue.ExpiryPolicy) {
	t.Helper()
	now := time.Now().UTC()
	d.addSource(t, id, domain.SourceActive)
	d.observe(t, id, id+"-a", "c-"+id+"-a", now.Add(-40*day))
	d.observe(t, id, id+"-b", "c-"+id+"-b", now.Add(-30*day))
	d.setWaiting(t, id, "opted_out", now.Add(-20*day))
	d.closedRun(t, id, "opted_out", now.Add(-6*time.Hour))
	got := d.expire(t, p)
	require.True(t, got[id].Parked)
}

func (d *dualDB) parkOpen(t *testing.T, id string) bool {
	t.Helper()
	parks, err := d.store.ListClosedSourceParks(d.ctx)
	require.NoError(t, err)
	for _, p := range parks {
		if p.SourceID == id {
			return true
		}
	}
	return false
}

// A release that hides nothing because another replica holds the source's
// sweep lease fails and leaves the park open; once the lease is free the
// release goes through, and a second release finds nothing parked.
func TestReleaseClosedSource_BusyLockKeepsThePark(t *testing.T) {
	d := newDualDB(t)
	p := jobqueue.ExpiryPolicy{ClosedGrace: 14 * day}
	d.parkClosed(t, "closed", p)

	released := false
	release := func() {
		if !released {
			released = true
			require.NoError(t, d.product.Exec(`DELETE FROM source_sweep_leases WHERE source_id = ?`, "closed").Error)
		}
	}
	t.Cleanup(release) // a failed assertion must not leave the lease held
	require.NoError(t, d.product.Exec(`INSERT INTO source_sweep_leases (source_id, owner, expires_at)
		VALUES (?, ?, now() + interval '5 minutes')`, "closed", "other-worker").Error)
	res, err := d.store.ReleaseClosedSource(d.ctx, "closed", "op@example.org", p, time.Now())
	require.ErrorIs(t, err, jobqueue.ErrReleaseBusy)
	require.True(t, res.Skipped)
	release()
	require.True(t, d.parkOpen(t, "closed"), "nothing was hidden, so the park stays open")
	h, _ := d.hidden(t, "c-closed-a")
	require.False(t, h)

	res, err = d.store.ReleaseClosedSource(d.ctx, "closed", "op@example.org", p, time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 2, res.Expired)
	require.False(t, d.parkOpen(t, "closed"))

	_, err = d.store.ReleaseClosedSource(d.ctx, "closed", "op@example.org", p, time.Now())
	require.ErrorIs(t, err, jobqueue.ErrNotParked)
}

// A closed source over the release ceiling is not released: nothing is
// hidden and the park stays open for a bounded follow-up.
func TestReleaseClosedSource_OverTheCeilingKeepsThePark(t *testing.T) {
	d := newDualDB(t)
	p := jobqueue.ExpiryPolicy{ClosedGrace: 14 * day}
	d.parkClosed(t, "big", p)
	old := time.Now().UTC().Add(-40 * day)
	// Clones of a parked listing, so the lineage rows have their canonicals.
	var cols []string
	require.NoError(t, d.product.Raw(`SELECT quote_ident(column_name) FROM information_schema.columns
		WHERE table_name = 'opportunities' AND is_generated = 'NEVER' ORDER BY ordinal_position`).Scan(&cols).Error)
	list := strings.Join(cols, ", ")
	require.NoError(t, d.product.Exec(`INSERT INTO opportunities (`+list+`)
		SELECT `+list+` FROM (SELECT (jsonb_populate_record(NULL::opportunities, to_jsonb(o)
			|| jsonb_build_object('canonical_id', 'bulk' || g, 'slug', o.slug || '-bulk' || g))).*
		FROM opportunities o, generate_series(1, 10000) g WHERE o.canonical_id = 'c-big-a') clone`).Error)
	require.NoError(t, d.product.Exec(`INSERT INTO opportunity_sources
		(canonical_id, source_id, external_id, apply_url, first_seen_at, last_seen_at, active)
		SELECT 'bulk' || g, 'big', 'bulk' || g, 'https://example.org/' || g, ?, ?, true
		FROM generate_series(1, 10000) g`, old, old).Error)

	res, err := d.store.ReleaseClosedSource(d.ctx, "big", "op@example.org", p, time.Now())
	require.ErrorIs(t, err, jobqueue.ErrReleaseTooLarge)
	require.True(t, res.Parked)
	require.Zero(t, res.Expired)
	require.True(t, d.parkOpen(t, "big"))
	require.EqualValues(t, 10002, d.count(t, `SELECT count(*) FROM opportunity_sources WHERE source_id = 'big' AND active`))
}

// MaxAge does not apply while the crawler waits on a source: a closed
// source still in grace, or one awaiting authorisation, observes nothing,
// so its listings would all age out. A source with no wait still ages out.
func TestExpireStale_MaxAgeSkipsWaitingSources(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, id := range []string{"in-grace", "auth-pending", "plain"} {
		d.addSource(t, id, domain.SourceActive)
		d.observe(t, id, "old-"+id, "c-old-"+id, now.Add(-40*day))
		d.crawlRun(t, id, domain.CrawlRunCompleted, now.Add(-time.Hour), 3)
	}
	d.setWaiting(t, "in-grace", "opted_out", now.Add(-3*day))
	d.closedRun(t, "in-grace", "opted_out", now.Add(-time.Hour))
	d.setWaiting(t, "auth-pending", "authorization_pending", now.Add(-60*day))

	d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 30 * day, MissedRuns: 5, ClosedGrace: 14 * day})
	for _, id := range []string{"in-grace", "auth-pending"} {
		h, _ := d.hidden(t, "c-old-"+id)
		require.False(t, h, "%s: a waiting source does not age out", id)
	}
	h, _ := d.hidden(t, "c-old-plain")
	require.True(t, h, "MaxAge still applies to a source with no wait")
}
