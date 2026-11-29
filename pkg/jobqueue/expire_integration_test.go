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

// MaxAge expires a listing whatever the crawl history: a paused source is
// not crawled, and a frontier source does not re-fetch listings it knows,
// so neither would ever refresh last_seen_at. The crawl-history rule does
// not apply to a frontier source.
func TestExpireStale_MaxAgeAndFrontierSources(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.addSource(t, "paused", domain.SourcePaused)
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
