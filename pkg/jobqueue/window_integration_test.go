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

func (d *dualDB) setBaseURL(t *testing.T, id, base string) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`UPDATE sources SET base_url = ? WHERE id = ?`, base, id).Error)
}

func (d *dualDB) truncatedRun(t *testing.T, source, truncated string, startedAt time.Time) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`INSERT INTO crawl_runs (id, source_id, status, started_at, jobs_found, completed_at, truncated)
		VALUES (?, ?, 'completed', ?, 100, ?, ?)`, xid.New().String(), source, startedAt, startedAt.Add(time.Minute), truncated).Error)
}

// The reviewer's case: a window-feed source (RemoteOK) has old runs
// recorded complete before window feeds were recognised, then only
// feed_window runs. Its crawl history must not drive the sweep: an older
// listing the feed no longer shows, but which is still live on the board,
// is not hidden. The same history on a whole-board source hides it.
func TestExpireStale_WindowFeedHistoryIsIgnored(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, tc := range []struct{ id, base string }{{"window", "https://remoteok.com"}, {"board", "https://board.example.org"}} {
		d.addSource(t, tc.id, domain.SourceActive)
		d.setBaseURL(t, tc.id, tc.base)
		d.observe(t, tc.id, "older-"+tc.id, "c-older-"+tc.id, now.Add(-12*day))
		for i := 0; i < 9; i++ {
			d.observe(t, tc.id, fmt.Sprintf("new-%s-%d", tc.id, i), fmt.Sprintf("c-new-%s-%d", tc.id, i), now.Add(-time.Hour))
		}
		d.truncatedRun(t, tc.id, "", now.Add(-10*day)) // recorded complete
		d.truncatedRun(t, tc.id, "", now.Add(-9*day))
		d.truncatedRun(t, tc.id, "feed_window", now.Add(-2*day))
		d.truncatedRun(t, tc.id, "feed_window", now.Add(-time.Hour))
	}

	got := d.expire(t, jobqueue.ExpiryPolicy{})
	require.Zero(t, got["window"].Expired)
	h, _ := d.hidden(t, "c-older-window")
	require.False(t, h, "a window feed's old runs say nothing about a listing it no longer shows")
	h, _ = d.hidden(t, "c-older-board")
	require.True(t, h, "the same history on a whole-board source still expires it")
}

// The crawler setup fixture (idempotent) marks a window-feed source's runs
// recorded complete as feed_window and supersedes its open and parked
// reconciles; other sources and finished commands are untouched. The worker
// supersedes a window source's reconcile it is handed anyway (an old
// crawler, ForceReconcile).
func TestWindowFeedFixtureAndReconcileGuard(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.addSource(t, "s1", domain.SourceActive)
	d.setBaseURL(t, "s1", "remoteok.io") // stored without a scheme
	d.addSource(t, "s2", domain.SourceActive)
	d.truncatedRun(t, "s1", "", now.Add(-2*day))
	d.truncatedRun(t, "s1", "max_pages", now.Add(-day))
	d.truncatedRun(t, "s2", "", now.Add(-day))
	cmd := func(id, source, status, outcome string) {
		require.NoError(t, d.crawl.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at, run_id, jobs_emitted, status, outcome)
			VALUES (?, 'reconcile_source', ?, ?, 'r', 5, ?, ?)`, id, source, now.Add(-time.Hour), status, outcome).Error)
	}
	cmd("pending1", "s1", "pending", "")
	cmd("parked1", "s1", "dead", "parked")
	cmd("done1", "s1", "done", "applied")
	cmd("other", "s2", "done", "applied")

	runs, commands, err := d.crawlStore().WindowFeedFixture(d.ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, runs)
	require.EqualValues(t, 2, commands)
	require.EqualValues(t, 1, d.countCrawl(t, `SELECT count(*) FROM crawl_runs WHERE source_id = 's1' AND truncated = 'feed_window'`))
	require.EqualValues(t, 1, d.countCrawl(t, `SELECT count(*) FROM crawl_runs WHERE source_id = 's2' AND truncated = ''`))
	for id, want := range map[string]string{"pending1": "superseded", "parked1": "superseded", "done1": "done", "other": "done"} {
		require.Equal(t, want, d.statusOf(t, id), id)
	}
	runs, commands, err = d.crawlStore().WindowFeedFixture(d.ctx)
	require.NoError(t, err)
	require.Zero(t, runs+commands, "idempotent")

	// The worker never applies a window source's reconcile it is handed.
	d.enforce(jobqueue.ReconcilePolicy{Grace: time.Hour, MaxFraction: 1, MaxRows: 100})
	d.observe(t, "s1", "old", "c-old", now.Add(-10*day))
	cmd("late", "s1", "pending", "")
	require.Equal(t, jobqueue.CommandSuperseded, d.runNextCommand(t))
	h, _ := d.hidden(t, "c-old")
	require.False(t, h)
}

func (d *dualDB) countCrawl(t *testing.T, q string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, d.crawl.Raw(q).Scan(&n).Error)
	return n
}

// A source a seed retirement paused is not coming back: its listings stay
// up until they age out by MaxAge. A source an operator paused keeps its
// listings (its staleness is the source's state, not the listings').
func TestExpireStale_RetiredSourcesAgeOut(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, tc := range []struct{ id, stoppedBy string }{{"retired", "seed-retire:remote-feeds-2026-12"}, {"operator", "op@example.org"}} {
		d.addSource(t, tc.id, domain.SourceActive)
		d.observe(t, tc.id, "old-"+tc.id, "c-old-"+tc.id, now.Add(-40*day))
		d.observe(t, tc.id, "new-"+tc.id, "c-new-"+tc.id, now.Add(-2*day))
		require.NoError(t, d.crawl.Exec(`UPDATE sources SET status = 'paused', last_stopped_by = ? WHERE id = ?`, tc.stoppedBy, tc.id).Error)
	}
	d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 30 * day})
	h, _ := d.hidden(t, "c-old-retired")
	require.True(t, h, "a retired source's listing ages out")
	h, _ = d.hidden(t, "c-new-retired")
	require.False(t, h, "until then it stays up")
	h, _ = d.hidden(t, "c-old-operator")
	require.False(t, h, "an operator's pause keeps the listings")
}

// All of a retired source's listings reach MaxAge together; the fraction
// breaker would park it for ever (and log an Error every sweep). It drains
// instead: at most MaxRows per sweep, oldest first, never parked.
func TestExpireStale_RetiredSourceDrainsPastTheBreaker(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	d.addSource(t, "retired", domain.SourceActive)
	for i := 0; i < 12; i++ {
		d.observe(t, "retired", fmt.Sprintf("old-%d", i), fmt.Sprintf("c-old-%d", i), now.Add(-40*day-time.Duration(i)*time.Hour))
	}
	require.NoError(t, d.crawl.Exec(`UPDATE sources SET status = 'paused', last_stopped_by = 'seed-retire:remote-feeds-2026-12' WHERE id = 'retired'`).Error)
	p := jobqueue.ExpiryPolicy{MaxAge: 30 * day, MaxRows: 5, MinRows: 2, MaxFraction: 0.3}
	hiddenCount := func() int {
		n := 0
		for i := 0; i < 12; i++ {
			if h, _ := d.hidden(t, fmt.Sprintf("c-old-%d", i)); h {
				n++
			}
		}
		return n
	}
	for sweep, want := range []int{5, 10, 12, 12} {
		got := d.expire(t, p)
		require.False(t, got["retired"].Parked, "sweep %d: never parked", sweep+1)
		require.Equal(t, want, hiddenCount(), "sweep %d", sweep+1)
	}
	h, _ := d.hidden(t, "c-old-11")
	require.True(t, h, "the oldest went first")
}
