//go:build integration

package jobqueue_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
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
// up until they age out by MaxAge. A source an operator paused recently keeps
// its listings (its staleness is the source's state, not the listings').
func TestExpireStale_RetiredSourcesAgeOut(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, id := range []string{"retired", "operator"} {
		d.addSource(t, id, domain.SourceActive)
		d.observe(t, id, "old-"+id, "c-old-"+id, now.Add(-40*day))
		d.observe(t, id, "new-"+id, "c-new-"+id, now.Add(-2*day))
	}
	d.retire(t, "retired")
	d.crawlRun(t, "operator", domain.CrawlRunFailed, now.Add(-2*day), 0)
	require.NoError(t, d.sources().PauseSource(d.ctx, "operator"))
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
	d.retire(t, "retired")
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

func (d *dualDB) sources() *repository.SourceRepository {
	return repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return d.crawl })
}

// retire applies a seed retirement to the source, as the setup Job does.
func (d *dualDB) retire(t *testing.T, id string) {
	t.Helper()
	var src domain.Source
	require.NoError(t, d.crawl.Where("id = ?", id).First(&src).Error)
	ok, err := repository.NewSeedRetirementRepository(func(context.Context, bool) *gorm.DB { return d.crawl }).
		ApplyOnce(d.ctx, "remote-feeds-2026-12", src.Type, src.BaseURL, time.Now().UTC())
	require.NoError(t, err)
	require.True(t, ok)
}

// The reviewer's case: a retired source an operator brought back, then
// paused again (or a health pause), is no longer retired: its listings are
// kept, not drained, until that pause has lasted for MaxAge. Any status change clears the retirement's marker.
func TestExpireStale_ReEnabledThenPausedSourceKeepsItsListings(t *testing.T) {
	d := newDualDB(t)
	now := time.Now().UTC()
	for _, id := range []string{"op-pause", "health-pause"} {
		d.addSource(t, id, domain.SourceActive)
		d.observe(t, id, "old-"+id, "c-old-"+id, now.Add(-40*day))
		d.retire(t, id)
		require.NoError(t, d.sources().EnableSource(d.ctx, id))
		d.crawlRun(t, id, domain.CrawlRunFailed, now.Add(-day), 0)
	}
	require.NoError(t, d.sources().PauseSource(d.ctx, "op-pause"))
	require.NoError(t, recordBreakerFailure(d.ctx, d.sources(), "health-pause", 0, 5))
	for _, id := range []string{"op-pause", "health-pause"} {
		var st string
		require.NoError(t, d.crawl.Raw(`SELECT status FROM sources WHERE id = ?`, id).Scan(&st).Error)
		require.Equal(t, "paused", st, id)
	}
	d.expire(t, jobqueue.ExpiryPolicy{MaxAge: 30 * day})
	for _, id := range []string{"op-pause", "health-pause"} {
		h, _ := d.hidden(t, "c-old-"+id)
		require.False(t, h, "%s: no longer retired, its listings are kept", id)
	}
}

// Equal last sightings (a whole board seen in one crawl) still drain: the
// chunk is taken by sighting, then id. The admin preview reports the same
// sweep (drained, not parked).
func TestExpireStale_RetiredSourceDrainsTiesAndPreviewAgrees(t *testing.T) {
	d := newDualDB(t)
	seen := time.Now().UTC().Add(-40 * day)
	d.addSource(t, "retired", domain.SourceActive)
	for i := 0; i < 12; i++ {
		d.observe(t, "retired", fmt.Sprintf("tie-%d", i), fmt.Sprintf("c-tie-%02d", i), seen)
	}
	d.retire(t, "retired")
	p := jobqueue.ExpiryPolicy{MaxAge: 30 * day, MaxRows: 5, MinRows: 2, MaxFraction: 0.3}

	preview, err := d.store.PreviewExpiry(d.ctx, p, time.Now())
	require.NoError(t, err)
	require.Len(t, preview, 1)
	require.True(t, preview[0].Drained)
	require.False(t, preview[0].Parked)
	require.EqualValues(t, 5, preview[0].WouldExpire)

	hiddenCount := func() int {
		n := 0
		for i := 0; i < 12; i++ {
			if h, _ := d.hidden(t, fmt.Sprintf("c-tie-%02d", i)); h {
				n++
			}
		}
		return n
	}
	for sweep, want := range []int{5, 10, 12} {
		got := d.expire(t, p)
		require.False(t, got["retired"].Parked)
		require.Equal(t, want, hiddenCount(), "sweep %d", sweep+1)
	}
}

// recordBreakerFailure records a failure outside any run, pausing at the
// breaker's threshold as the page-completed handler does when the
// mass-failure valve is not open.
func recordBreakerFailure(ctx context.Context, sources *repository.SourceRepository, id string, health float64, consecutive int) error {
	_, err := sources.RecordFailure(ctx, id, "", health, consecutive, consecutive >= repository.AutoPauseFailures)
	return err
}
