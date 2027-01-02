//go:build integration

package jobqueue_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

const day = 24 * time.Hour

// crawlRun records a crawl run of source on the crawl database.
func (d *dualDB) crawlRun(t *testing.T, source string, status domain.CrawlRunStatus, startedAt time.Time, found int) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`INSERT INTO crawl_runs (id, source_id, status, started_at, jobs_found, completed_at)
		VALUES (?, ?, ?, ?, ?, ?)`, xid.New().String(), source, string(status), startedAt, found, startedAt.Add(time.Minute)).Error)
}

// observe ingests one observation of listing canonical by source at seenAt.
func (d *dualDB) observe(t *testing.T, source, external, canonical string, seenAt time.Time) {
	t.Helper()
	item := d.enqueueAndClaim(t, source, "hk-"+canonical, external)
	_, err := d.store.Complete(d.ctx, item, jobqueue.Canonical{
		CandidateID: canonical, HardKey: "hk-" + canonical, Kind: "job", SourceID: source,
		ExternalID: external, Title: "Engineer", ApplyURL: "https://x.test/" + external,
		SeenAt: seenAt, Attributes: map[string]any{},
	})
	require.NoError(t, err)
}

func (d *dualDB) expire(t *testing.T, p jobqueue.ExpiryPolicy) map[string]jobqueue.SourceExpiry {
	t.Helper()
	res, err := d.store.ExpireStale(d.ctx, p, time.Now())
	require.NoError(t, err)
	out := map[string]jobqueue.SourceExpiry{}
	for _, r := range res {
		out[r.SourceID] = r
	}
	return out
}

// H7: a listing its source stopped showing is taken down by the expiry
// sweep, though no crawl of the source was ever vouched for as complete (no
// reconcile_source): unseen for 7 days and missed by the source's last two
// completed crawls. Fresh listings stay; a later observation brings it back.
func TestExpireStale_HidesListingsTheSourceStoppedShowing(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	now := time.Now().UTC()
	d.observe(t, "s1", "gone", "c-gone", now.Add(-10*day))
	for i := 0; i < 9; i++ {
		d.observe(t, "s1", fmt.Sprintf("live-%d", i), fmt.Sprintf("c-live-%d", i), now.Add(-time.Hour))
	}
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-5*day), 9)
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-2*time.Hour), 9)

	got := d.expire(t, jobqueue.ExpiryPolicy{})
	require.EqualValues(t, 1, got["s1"].Expired)
	require.EqualValues(t, 10, got["s1"].Active)
	h, reason := d.hidden(t, "c-gone")
	require.True(t, h)
	require.Equal(t, "not seen on its source for too long", reason)
	h, _ = d.hidden(t, "c-live-0")
	require.False(t, h)

	// Re-observed: the listing is back.
	d.observe(t, "s1", "gone-again", "c-gone", time.Now().UTC())
	h, _ = d.hidden(t, "c-gone")
	require.False(t, h, "a re-observed listing is public again")

	// A second sweep is a no-op.
	got = d.expire(t, jobqueue.ExpiryPolicy{})
	require.Zero(t, got["s1"].Expired)
}

// The sweep needs evidence that the source is being crawled and still
// observes listings: too few completed runs since the listing was seen, runs
// that observed nothing (blocked, challenge pages) or failed runs, or a
// listing seen within MinAge, expire nothing.
func TestExpireStale_NeedsCrawlEvidence(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name   string
		seenAt time.Time
		runs   func(d *dualDB, t *testing.T)
	}{
		{"one completed run since", now.Add(-10 * day), func(d *dualDB, t *testing.T) {
			d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-20*day), 5)
			d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-time.Hour), 5)
		}},
		{"runs observed nothing", now.Add(-10 * day), func(d *dualDB, t *testing.T) {
			d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-5*day), 0)
			d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-time.Hour), 0)
		}},
		{"runs failed", now.Add(-10 * day), func(d *dualDB, t *testing.T) {
			d.crawlRun(t, "s1", domain.CrawlRunFailed, now.Add(-5*day), 5)
			d.crawlRun(t, "s1", domain.CrawlRunFailed, now.Add(-time.Hour), 5)
		}},
		{"seen within the minimum age", now.Add(-3 * day), func(d *dualDB, t *testing.T) {
			d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-2*day), 5)
			d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-time.Hour), 5)
		}},
		{"no crawl history", now.Add(-10 * day), func(*dualDB, *testing.T) {}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDualDB(t)
			d.addSource(t, "s1", domain.SourceActive)
			d.observe(t, "s1", "old", "c-old", tc.seenAt)
			tc.runs(d, t)
			got := d.expire(t, jobqueue.ExpiryPolicy{MinAge: 7 * day})
			require.Zero(t, got["s1"].Expired)
			h, _ := d.hidden(t, "c-old")
			require.False(t, h)
		})
	}
}

// MaxAge expires a listing whatever the crawl history: a source nobody has
// crawled since, and a frontier source that does not re-fetch listings it
// knows, would never refresh last_seen_at. The crawl-history rule does not
// apply to a frontier source.
func TestExpireStale_MaxAgeAndFrontierSources(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.addSource(t, "paused", domain.SourceActive)
	d.observe(t, "paused", "p-old", "c-p-old", now.Add(-31*day))
	d.observe(t, "paused", "p-mid", "c-p-mid", now.Add(-10*day))
	for i := 0; i < 8; i++ {
		d.observe(t, "paused", fmt.Sprintf("p-%d", i), fmt.Sprintf("c-p-%d", i), now.Add(-time.Hour))
	}
	d.addSource(t, "front", domain.SourceActive)
	require.NoError(t, d.crawl.Exec(`UPDATE sources SET frontier_enabled=true WHERE id='front'`).Error)
	d.observe(t, "front", "f-mid", "c-f-mid", now.Add(-10*day))
	for i := 0; i < 8; i++ {
		d.observe(t, "front", fmt.Sprintf("f-%d", i), fmt.Sprintf("c-f-%d", i), now.Add(-time.Hour))
	}
	d.crawlRun(t, "front", domain.CrawlRunCompleted, now.Add(-5*day), 5)
	d.crawlRun(t, "front", domain.CrawlRunCompleted, now.Add(-time.Hour), 5)

	got := d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 30 * day})
	require.EqualValues(t, 1, got["paused"].Expired)
	h, _ := d.hidden(t, "c-p-old")
	require.True(t, h, "unseen past MaxAge")
	h, _ = d.hidden(t, "c-p-mid")
	require.False(t, h, "a paused source has no crawls since; only MaxAge applies")
	h, _ = d.hidden(t, "c-f-mid")
	require.False(t, h, "a frontier listing is not re-fetched, so missing crawls prove nothing")

	// MaxAge = 0 disables the rule.
	d.observe(t, "paused", "p-old2", "c-p-old2", now.Add(-60*day))
	got = d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 0})
	require.Zero(t, got["paused"].Expired)
}

// The breaker leaves a source alone when a sweep would hide too much of it
// (a crawl that silently stopped observing most of the board), and dry-run
// measures without hiding.
func TestExpireStale_BreakerAndDryRun(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	now := time.Now().UTC()
	for i := 0; i < 8; i++ {
		d.observe(t, "s1", fmt.Sprintf("old-%d", i), fmt.Sprintf("c-old-%d", i), now.Add(-10*day))
	}
	d.observe(t, "s1", "live-1", "c-live-1", now.Add(-time.Hour))
	d.observe(t, "s1", "live-2", "c-live-2", now.Add(-time.Hour))
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-5*day), 2)
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-2*time.Hour), 2)

	got := d.expire(t, jobqueue.ExpiryPolicy{})
	require.True(t, got["s1"].Parked, "8 of 10 is over the 30%% breaker")
	require.EqualValues(t, 8, got["s1"].WouldExpire)
	require.Zero(t, got["s1"].Expired)

	got = d.expire(t, jobqueue.ExpiryPolicy{Mode: jobqueue.ReconcileDryRun, MaxFraction: 1})
	require.False(t, got["s1"].Parked)
	require.EqualValues(t, 8, got["s1"].WouldExpire)
	require.Zero(t, got["s1"].Expired)
	var hidden int64
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunities WHERE hidden`).Scan(&hidden).Error)
	require.Zero(t, hidden)

	got = d.expire(t, jobqueue.ExpiryPolicy{MaxFraction: 1})
	require.EqualValues(t, 8, got["s1"].Expired, "raised limits let the reviewed sweep through")

	got = d.expire(t, jobqueue.ExpiryPolicy{Mode: jobqueue.ReconcileOff})
	require.Empty(t, got)
}

// A listing another source still shows stays public, and a moderation
// reason is kept.
func TestExpireStale_KeepsListingsOtherSourcesCarryAndModerationReasons(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.addSource(t, "s1", domain.SourceActive)
	d.addSource(t, "s2", domain.SourceActive)
	d.observe(t, "s1", "shared-a", "c-shared", now.Add(-10*day))
	d.observe(t, "s2", "shared-b", "c-shared", now.Add(-time.Hour))
	d.observe(t, "s1", "mod", "c-mod", now.Add(-10*day))
	for i := 0; i < 8; i++ {
		d.observe(t, "s1", fmt.Sprintf("live-%d", i), fmt.Sprintf("c-live-%d", i), now.Add(-time.Hour))
	}
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden=true, hidden_reason='moderation: scam' WHERE canonical_id='c-mod'`).Error)
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-5*day), 8)
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-2*time.Hour), 8)

	got := d.expire(t, jobqueue.ExpiryPolicy{})
	require.Zero(t, got["s1"].Expired)
	require.EqualValues(t, 1, got["s1"].WouldExpire, "only c-mod loses its last lineage")
	h, _ := d.hidden(t, "c-shared")
	require.False(t, h, "s2 still shows it")
	_, reason := d.hidden(t, "c-mod")
	require.Equal(t, "moderation: scam", reason)
	var active bool
	require.NoError(t, d.product.Raw(`SELECT active FROM opportunity_sources WHERE canonical_id='c-shared' AND source_id='s1'`).Scan(&active).Error)
	require.False(t, active, "s1's stale lineage is deactivated even though the listing stays")
}

// crawlRunTruncated records a completed run that stopped short of the board.
func (d *dualDB) crawlRunTruncated(t *testing.T, source string, startedAt time.Time, found int, why string) {
	t.Helper()
	d.crawlRun(t, source, domain.CrawlRunCompleted, startedAt, found)
	require.NoError(t, d.crawl.Exec(`UPDATE crawl_runs SET truncated=? WHERE source_id=? AND started_at=?`, why, source, startedAt).Error)
}

// S1: a capped feed (page cap, newest-N API, skipped detail fetches) shows
// only part of its board on every run, so its completed runs prove nothing
// about a listing they did not show: a live listing that merely dropped out
// of the window is not hidden after 7 days. Only MaxAge applies to it; a
// source whose runs saw the whole board still expires by the soft rule.
func TestExpireStale_TruncatedRunsDoNotCountAsEvidence(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.addSource(t, "capped", domain.SourceActive)
	d.addSource(t, "full", domain.SourceActive)
	for _, src := range []string{"capped", "full"} {
		d.observe(t, src, src+"-old", "c-"+src+"-old", now.Add(-10*day))
		d.observe(t, src, src+"-ancient", "c-"+src+"-ancient", now.Add(-31*day))
		for i := 0; i < 8; i++ {
			d.observe(t, src, fmt.Sprintf("%s-live-%d", src, i), fmt.Sprintf("c-%s-live-%d", src, i), now.Add(-time.Hour))
		}
	}
	d.crawlRunTruncated(t, "capped", now.Add(-5*day), 9, "max_pages")
	d.crawlRunTruncated(t, "capped", now.Add(-2*time.Hour), 9, "unpaginated_listing")
	d.crawlRun(t, "full", domain.CrawlRunCompleted, now.Add(-5*day), 9)
	d.crawlRun(t, "full", domain.CrawlRunCompleted, now.Add(-2*time.Hour), 9)

	got := d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 30 * day})
	h, _ := d.hidden(t, "c-capped-old")
	require.False(t, h, "truncated runs cannot vouch that the listing is gone")
	h, _ = d.hidden(t, "c-capped-ancient")
	require.True(t, h, "the 30-day MaxAge rule still applies to a capped source")
	require.EqualValues(t, 1, got["capped"].Expired)
	h, _ = d.hidden(t, "c-full-old")
	require.True(t, h, "runs that saw the whole board expire it after 7 days")
}

// S2: the hide statement only considers canonicals whose lineage the sweep
// just deactivated, so Expired equals what the breaker measured; a listing
// of the source whose lineage was already inactive (and visible for another
// reason) is not swept up and counted.
func TestExpireStale_HidesOnlyWhatItDeactivated(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.addSource(t, "s1", domain.SourceActive)
	d.observe(t, "s1", "gone", "c-gone", now.Add(-10*day))
	d.observe(t, "s1", "unrelated", "c-unrelated", now.Add(-time.Hour))
	for i := 0; i < 8; i++ {
		d.observe(t, "s1", fmt.Sprintf("live-%d", i), fmt.Sprintf("c-live-%d", i), now.Add(-time.Hour))
	}
	require.NoError(t, d.product.Exec(`UPDATE opportunity_sources SET active=false WHERE canonical_id='c-unrelated'`).Error)
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-5*day), 9)
	d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-2*time.Hour), 9)

	got := d.expire(t, jobqueue.ExpiryPolicy{})
	require.EqualValues(t, 1, got["s1"].WouldExpire)
	require.EqualValues(t, got["s1"].WouldExpire, got["s1"].Expired, "what was hidden is what the breaker measured")
	h, _ := d.hidden(t, "c-gone")
	require.True(t, h)
	h, _ = d.hidden(t, "c-unrelated")
	require.False(t, h, "not part of this sweep")
}

// S3: a global per-sweep cap sits on top of the per-source limits: a source
// whose takedown would exceed it waits for the next sweep, and the sweep
// stops there.
func TestExpireStale_GlobalSweepCap(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, src := range []string{"s1", "s2", "s3"} {
		d.addSource(t, src, domain.SourceActive)
		for i := 0; i < 5; i++ {
			d.observe(t, src, fmt.Sprintf("%s-old-%d", src, i), fmt.Sprintf("c-%s-old-%d", src, i), now.Add(-10*day))
		}
		for i := 0; i < 20; i++ {
			d.observe(t, src, fmt.Sprintf("%s-live-%d", src, i), fmt.Sprintf("c-%s-live-%d", src, i), now.Add(-time.Hour))
		}
		d.crawlRun(t, src, domain.CrawlRunCompleted, now.Add(-5*day), 25)
		d.crawlRun(t, src, domain.CrawlRunCompleted, now.Add(-2*time.Hour), 25)
	}
	hiddenIn := func(src string) (n int) {
		for i := 0; i < 5; i++ {
			if h, _ := d.hidden(t, fmt.Sprintf("c-%s-old-%d", src, i)); h {
				n++
			}
		}
		return n
	}
	p := jobqueue.ExpiryPolicy{MaxRows: 5, MaxTotal: 7}

	got := d.expire(t, p)
	require.EqualValues(t, 5, got["s1"].Expired)
	require.True(t, got["s2"].Deferred, "5 more would take the sweep past the cap of 7")
	require.Zero(t, got["s2"].Expired)
	require.NotContains(t, got, "s3", "the sweep stopped at the cap")
	require.Equal(t, 5, hiddenIn("s1"))
	require.Zero(t, hiddenIn("s2"))
	require.Zero(t, hiddenIn("s3"))

	got = d.expire(t, p)
	require.EqualValues(t, 5, got["s2"].Expired, "the next sweep carries on")
	require.True(t, got["s3"].Deferred)
}

// S4: MaxAge is a rolling window, so only a healthy source ages out by it:
// a blocked, degraded, tuning-flagged or failing source keeps its listings
// (its staleness is not evidence they are gone), and a paused one keeps them
// until it has been paused for MaxAge.
func TestExpireStale_MaxAgeSkipsUnhealthySources(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name    string
		prepare func(d *dualDB, t *testing.T)
		expired int64
	}{
		{"healthy", func(*dualDB, *testing.T) {}, 1},
		{"paused, last crawled within MaxAge", func(d *dualDB, t *testing.T) {
			d.crawlRun(t, "s1", domain.CrawlRunFailed, now.Add(-29*day), 0)
			d.setStatus(t, "s1", domain.SourcePaused)
		}, 0},
		{"paused for MaxAge", func(d *dualDB, t *testing.T) {
			d.crawlRun(t, "s1", domain.CrawlRunCompleted, now.Add(-31*day), 9)
			d.setStatus(t, "s1", domain.SourcePaused)
		}, 1},
		{"blocked", func(d *dualDB, t *testing.T) { d.setStatus(t, "s1", domain.SourceBlocked) }, 0},
		{"degraded", func(d *dualDB, t *testing.T) { d.setStatus(t, "s1", domain.SourceDegraded) }, 0},
		{"needs tuning", func(d *dualDB, t *testing.T) {
			require.NoError(t, d.crawl.Exec(`UPDATE sources SET needs_tuning=true WHERE id='s1'`).Error)
		}, 0},
		{"failing crawls", func(d *dualDB, t *testing.T) {
			require.NoError(t, d.crawl.Exec(`UPDATE sources SET consecutive_failures=3 WHERE id='s1'`).Error)
		}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDualDB(t)
			d.addSource(t, "s1", domain.SourceActive)
			d.observe(t, "s1", "ancient", "c-ancient", now.Add(-31*day))
			for i := 0; i < 8; i++ {
				d.observe(t, "s1", fmt.Sprintf("live-%d", i), fmt.Sprintf("c-live-%d", i), now.Add(-time.Hour))
			}
			tc.prepare(d, t)
			got := d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 30 * day})
			require.Equal(t, tc.expired, got["s1"].Expired)
			h, _ := d.hidden(t, "c-ancient")
			require.Equal(t, tc.expired == 1, h)
		})
	}
}

// N4: reconciliation takes the same per-source lease as the expiry sweep, so
// the two never overlap on a source: while a sweep holds it, reconcile waits;
// while reconcile holds it, the sweep skips the source.
func TestReconcileAndExpiry_ShareThePerSourceLock(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour, MaxFraction: 0.5, MaxRows: 100})
	now := time.Now().UTC()
	d.ingest(t, "r0", "gone", "hk-gone", "c-gone", now.Add(-72*time.Hour))
	d.ingest(t, "r0", "live", "hk-live", "c-live", now.Add(-72*time.Hour))
	d.previousPass(t, now.Add(-60*time.Hour))
	runStartedAt := now
	d.ingest(t, "r1", "live-b", "hk-live", "c-live", time.Now().UTC().Add(time.Millisecond))
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)

	require.NoError(t, d.product.Exec(`INSERT INTO source_sweep_leases (source_id, owner, expires_at)
		VALUES (?, ?, now() + interval '5 minutes')`, "s1", "other-worker").Error)
	done := make(chan jobqueue.CommandOutcome, 1)
	go func() {
		cmd, err := d.store.ClaimCatalogCommand(d.ctx, "w1", time.Minute)
		if err != nil || cmd == nil {
			done <- ""
			return
		}
		out, _ := d.store.RunCatalogCommand(d.ctx, *cmd)
		done <- out
	}()
	select {
	case out := <-done:
		t.Fatalf("reconcile ran (%s) while another sweep held the source lease", out)
	case <-time.After(500 * time.Millisecond):
	}
	require.NoError(t, d.product.Exec(`DELETE FROM source_sweep_leases WHERE source_id = ?`, "s1").Error)
	select {
	case out := <-done:
		require.Equal(t, jobqueue.CommandApplied, out)
	case <-time.After(10 * time.Second):
		t.Fatal("reconcile did not resume after the lease was released")
	}
	h, _ := d.hidden(t, "c-gone")
	require.True(t, h)
}

// N5: a moderator's hide (admin hide, flag resolution, operator removal)
// survives a re-crawl of the listing; a hide derived from the lineage (by
// reconcile or expiry) is undone by it.
func TestIngest_KeepsModeratorHidesButRestoresLineageHides(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	now := time.Now().UTC()
	for _, c := range []string{"c-admin", "c-flag", "c-removed", "c-expired", "c-reconciled", "c-stopped"} {
		d.observe(t, "s1", "e-"+c, c, now.Add(-time.Hour))
	}
	set := func(c, reason string) {
		require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden=true, hidden_reason=? WHERE canonical_id=?`, reason, c).Error)
	}
	set("c-admin", "operator_sanitize")
	set("c-flag", "flag_resolved_hide: scam")
	set("c-removed", "operator_removed")
	set("c-expired", "not seen on its source for too long")
	set("c-reconciled", "not observed in latest full crawl")
	set("c-stopped", "source stopped: operator")

	for _, c := range []string{"c-admin", "c-flag", "c-removed", "c-expired", "c-reconciled", "c-stopped"} {
		d.observe(t, "s1", "again-"+c, c, now)
	}
	for _, c := range []string{"c-admin", "c-flag", "c-removed"} {
		h, reason := d.hidden(t, c)
		require.True(t, h, "%s: a re-crawl must not un-hide a moderated listing", c)
		require.NotEmpty(t, reason, c)
	}
	_, reason := d.hidden(t, "c-flag")
	require.Equal(t, "flag_resolved_hide: scam", reason, "the moderator's reason is kept")
	for _, c := range []string{"c-expired", "c-reconciled", "c-stopped"} {
		h, reason := d.hidden(t, c)
		require.False(t, h, "%s: a lineage-derived hide is restored by a fresh observation", c)
		require.Empty(t, reason, c)
	}
}
