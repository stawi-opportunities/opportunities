//go:build integration

package jobqueue_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// crawlStore is the queue handle the crawler holds: the crawl DB only.
func (d *dualDB) crawlStore() *jobqueue.Store {
	return jobqueue.NewProducer(func(context.Context, bool) *gorm.DB { return d.crawl }, 0)
}

// enforce sets an enforcing reconcile policy with the given limits (zero
// limits take the defaults).
func (d *dualDB) enforce(p jobqueue.ReconcilePolicy) {
	p.Mode = jobqueue.ReconcileEnforce
	d.store.WithReconcilePolicy(p)
}

// runNextCommand claims the oldest runnable command and applies it, as the
// worker's CatalogCommandRunner does.
func (d *dualDB) runNextCommand(t *testing.T) jobqueue.CommandOutcome {
	t.Helper()
	cmd, err := d.store.ClaimCatalogCommand(d.ctx, "w1", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, cmd)
	out, err := d.store.RunCatalogCommand(d.ctx, *cmd)
	require.NoError(t, err)
	return out
}

// ingest enqueues one item of a crawl run, claims it and completes it with
// the given observation time. Returns nothing; the listing is on the product DB.
func (d *dualDB) ingest(t *testing.T, runID, external, hardKey, canonical string, seenAt time.Time) {
	t.Helper()
	item := d.enqueueForRun(t, runID, external, hardKey)
	_, err := d.store.Complete(d.ctx, item, jobqueue.Canonical{
		CandidateID: canonical, HardKey: hardKey, Kind: "job", SourceID: "s1",
		ExternalID: external, Title: "Engineer", ApplyURL: "https://x.test/" + external,
		SeenAt: seenAt, Attributes: map[string]any{},
	})
	require.NoError(t, err)
}

// enqueueForRun queues and claims one item that a crawl run observed.
func (d *dualDB) enqueueForRun(t *testing.T, runID, external, hardKey string) jobqueue.Item {
	t.Helper()
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
		VariantID: "v-" + external, SourceID: "s1", ExternalID: external, HardKey: hardKey,
		Kind: "job", Title: "Engineer", ApplyURL: "https://x.test/" + external, ScrapedAt: time.Now().UTC(),
	}))
	require.NoError(t, err)
	require.NoError(t, d.store.Enqueue(d.ctx, jobqueue.EnqueueRequest{
		VariantID: "v-" + external, SourceID: "s1", CrawlRunID: runID, IdempotencyKey: "k-" + external, Payload: body,
	}))
	items, err := d.store.Claim(d.ctx, "worker-"+external, 1, time.Minute)
	require.NoError(t, err)
	require.Len(t, items, 1)
	return items[0]
}

func (d *dualDB) requestReconcile(t *testing.T, runID string, startedAt time.Time, found, emitted int) {
	t.Helper()
	require.NoError(t, d.crawlStore().RequestSourceReconcile(d.ctx, jobqueue.ReconcileRequest{
		SourceID: "s1", RunID: runID, CrawlStartedAt: startedAt, JobsFound: found, JobsEmitted: emitted,
	}))
}

func (d *dualDB) commandError(t *testing.T) string {
	t.Helper()
	var msg *string
	require.NoError(t, d.crawl.Raw(`SELECT last_error FROM catalog_commands ORDER BY created_at DESC LIMIT 1`).Row().Scan(&msg))
	if msg == nil {
		return ""
	}
	return *msg
}

// previousPass records an earlier complete pass of s1 that started at cutoff
// (its reconcile command already processed).
func (d *dualDB) previousPass(t *testing.T, cutoff time.Time) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at, status, outcome, created_at)
		VALUES (?, 'reconcile_source', 's1', ?, 'done', 'dry_run', ?)`, "prev"+cutoff.Format("150405.000000"), cutoff, cutoff).Error)
}

func (d *dualDB) statusOf(t *testing.T, id string) string {
	t.Helper()
	var st string
	require.NoError(t, d.crawl.Raw(`SELECT status FROM catalog_commands WHERE id = ?`, id).Scan(&st).Error)
	return st
}

// fleet seeds `n` listings of source s1 observed at seenAt by run "r0".
func (d *dualDB) fleet(t *testing.T, n int, seenAt time.Time) {
	t.Helper()
	for i := 0; i < n; i++ {
		d.ingest(t, "r0", fmt.Sprintf("old-%d", i), fmt.Sprintf("hk-%d", i), fmt.Sprintf("c-%d", i), seenAt)
	}
}

// F26: once a complete crawl reconciles the source in enforce mode, a listing
// unseen for longer than the grace period is deactivated and hidden on the
// product database; listings the crawl observed stay. The crawler (crawl DB
// only) records the request; the dual-DB worker applies it.
func TestReconcileSource_Enforce_DeactivatesListingsGoneLongerThanGrace(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour, MaxFraction: 0.5, MaxRows: 100})

	long := time.Now().UTC().Add(-72 * time.Hour)
	recent := time.Now().UTC().Add(-24 * time.Hour)
	d.ingest(t, "r0", "gone-long", "hk-gone-long", "c-gone-long", long) // missed for 3 days
	d.ingest(t, "r0", "gone-recent", "hk-gone-recent", "c-gone-recent", recent)
	d.ingest(t, "r0", "live-a", "hk-live", "c-live", long)
	// The previous complete pass started 60h ago: gone-long was missed by it
	// and by this one; gone-recent was seen after it (missed once).
	d.previousPass(t, time.Now().UTC().Add(-60*time.Hour))

	runStartedAt := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	d.ingest(t, "r1", "live-b", "hk-live", "c-live", time.Now().UTC())
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)

	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))

	h, reason := d.hidden(t, "c-gone-long")
	require.True(t, h, "missed two consecutive complete passes and older than the grace period: hidden")
	require.Equal(t, "not observed in latest full crawl", reason)
	h, _ = d.hidden(t, "c-gone-recent")
	require.False(t, h, "missed once: still visible")
	h, _ = d.hidden(t, "c-live")
	require.False(t, h, "observed by the crawl: visible")
	require.False(t, d.crawl.Migrator().HasTable("opportunities"), "the crawl DB never received catalog tables")

	// A later crawl that observes it again re-shows it.
	d.ingest(t, "r2", "gone-long-2", "hk-gone-long", "c-gone-long", time.Now().UTC())
	h, _ = d.hidden(t, "c-gone-long")
	require.False(t, h)
}

// Dry-run mode: the reconcile reports what it would deactivate and changes
// nothing.
func TestReconcileSource_DryRunChangesNothing(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.store.WithReconcilePolicy(jobqueue.ReconcilePolicy{Mode: jobqueue.ReconcileDryRun})
	d.fleet(t, 5, time.Now().UTC().Add(-30*24*time.Hour))
	d.previousPass(t, time.Now().UTC().Add(-time.Hour))
	runStartedAt := time.Now().UTC()
	for i := 1; i < 5; i++ { // the crawl re-observes all but c-0
		d.ingest(t, "r1", fmt.Sprintf("new-%d", i), fmt.Sprintf("hk-%d", i), fmt.Sprintf("c-%d", i), time.Now().UTC())
	}
	d.requestReconcile(t, "r1", runStartedAt, 4, 4)

	require.Equal(t, jobqueue.CommandDryRun, d.runNextCommand(t))
	h, _ := d.hidden(t, "c-0")
	require.False(t, h, "dry-run hides nothing")
	var active int64
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunity_sources WHERE active`).Scan(&active).Error)
	require.EqualValues(t, 9, active, "dry-run deactivates no lineage")
	require.Equal(t, "done", d.commandStatus(t))
	require.Contains(t, d.commandError(t), "dry-run: would deactivate 1 of 5")
}

// H7: with no policy configured (RECONCILE_MODE unset) the worker enforces:
// a listing that vanished from its source is hidden, within the default
// breaker, and listings the crawl observed stay. Dry-run used to be the
// default, so closed listings were never taken down in production.
func TestReconcileSource_DefaultPolicyEnforces(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.fleet(t, 10, time.Now().UTC().Add(-30*24*time.Hour))
	d.previousPass(t, time.Now().UTC().Add(-time.Hour))
	runStartedAt := time.Now().UTC()
	for i := 1; i < 10; i++ { // the crawl re-observes all but c-0
		d.ingest(t, "r1", fmt.Sprintf("new-%d", i), fmt.Sprintf("hk-%d", i), fmt.Sprintf("c-%d", i), time.Now().UTC())
	}
	d.requestReconcile(t, "r1", runStartedAt, 9, 9)

	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	h, reason := d.hidden(t, "c-0")
	require.True(t, h, "the vanished listing is taken down")
	require.Equal(t, "not observed in latest full crawl", reason)
	for i := 1; i < 10; i++ {
		h, _ = d.hidden(t, fmt.Sprintf("c-%d", i))
		require.False(t, h, "observed listings stay public")
	}
}

// H7: under the default policy the breaker still parks a mass deactivation
// (9 of 10 listings gone looks like a blocked or half-rendered crawl).
func TestReconcileSource_DefaultPolicyBreakerParksMassHide(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.fleet(t, 10, time.Now().UTC().Add(-30*24*time.Hour))
	d.previousPass(t, time.Now().UTC().Add(-time.Hour))
	runStartedAt := time.Now().UTC()
	d.ingest(t, "r1", "new-0", "hk-0", "c-0", time.Now().UTC())
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)

	require.Equal(t, jobqueue.CommandParked, d.runNextCommand(t))
	require.Equal(t, "dead", d.commandStatus(t))
	var hidden int64
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunities WHERE hidden`).Scan(&hidden).Error)
	require.Zero(t, hidden, "a parked reconcile hides nothing")
}

// Blast-radius breaker: a reconcile that would deactivate more than the
// allowed share (or number) of the source's active listings is parked and
// alerted on, never applied. This is what a blocked, challenge-page or
// half-rendered crawl looks like.
func TestReconcileSource_BreakerParksAMassDeactivation(t *testing.T) {
	cases := []struct {
		name   string
		policy jobqueue.ReconcilePolicy
		active int
	}{
		{name: "over the fraction", policy: jobqueue.ReconcilePolicy{MaxFraction: 0.3, MaxRows: 1000}, active: 10},
		{name: "over the row cap", policy: jobqueue.ReconcilePolicy{MaxFraction: 1, MaxRows: 3}, active: 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDualDB(t)
			d.addSource(t, "s1", domain.SourceActive)
			d.enforce(tc.policy)
			d.fleet(t, tc.active, time.Now().UTC().Add(-30*24*time.Hour))
			d.previousPass(t, time.Now().UTC().Add(-time.Hour))

			// The crawl "completed" but only saw one listing.
			runStartedAt := time.Now().UTC()
			d.ingest(t, "r1", "seen", "hk-0", "c-0", time.Now().UTC())
			d.requestReconcile(t, "r1", runStartedAt, 1, 1)

			require.Equal(t, jobqueue.CommandParked, d.runNextCommand(t))
			for i := 0; i < tc.active; i++ {
				h, _ := d.hidden(t, fmt.Sprintf("c-%d", i))
				require.False(t, h, "a parked reconcile hides nothing")
			}
			require.Equal(t, "dead", d.commandStatus(t), "parked commands are alerted on (dead backlog)")
			require.Contains(t, d.commandError(t), fmt.Sprintf("parked: would deactivate %d of %d", tc.active-1, tc.active))
			dead, _, err := d.store.CommandBacklog(d.ctx, time.Hour)
			require.NoError(t, err)
			require.EqualValues(t, 1, dead)
		})
	}
}

// Ingest work of the crawl still queued must land before the reconcile (or
// its listings would be hidden until the worker caught up); a crawl whose
// items died never observed those listings, so its reconcile is aborted.
func TestReconcileSource_WaitsForTheCrawlsIngest_AbortsOnDeadItems(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{MaxFraction: 1, MaxRows: 100})
	d.ingest(t, "r0", "a", "hk-1", "c1", time.Now().UTC().Add(-time.Hour))

	runStartedAt := time.Now().UTC()
	queued := d.enqueueForRun(t, "r1", "b", "hk-1") // observed by r1, not yet processed
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)
	require.Equal(t, jobqueue.CommandDeferred, d.runNextCommand(t))

	// The item dies instead of landing.
	require.NoError(t, d.store.Retry(d.ctx, queued, fmt.Errorf("boom"), 1))
	require.NoError(t, d.crawl.Exec(`UPDATE catalog_commands SET available_at=now()`).Error)
	require.Equal(t, jobqueue.CommandAborted, d.runNextCommand(t))
	h, _ := d.hidden(t, "c1")
	require.False(t, h, "an aborted reconcile hides nothing")
	require.Contains(t, d.commandError(t), "dead")
}

func TestReconcileSource_SupersededWhenSourceStopped(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.ingest(t, "r0", "a", "hk-1", "c1", time.Now().UTC())
	d.requestReconcile(t, "r1", time.Now().UTC(), 1, 1)
	d.setStatus(t, "s1", domain.SourceDisabled)
	require.Equal(t, jobqueue.CommandSuperseded, d.runNextCommand(t))
}

// A crawl that found nothing proves nothing: the request is refused.
func TestRequestSourceReconcile_RefusesAnEmptyCrawl(t *testing.T) {
	d := newDualDB(t)
	for _, req := range []jobqueue.ReconcileRequest{
		{SourceID: "s1", RunID: "r1", CrawlStartedAt: time.Now().UTC(), JobsFound: 0, JobsEmitted: 0},
		{SourceID: "s1", RunID: "r1", CrawlStartedAt: time.Now().UTC(), JobsFound: 5, JobsEmitted: 0},
	} {
		require.ErrorIs(t, d.crawlStore().RequestSourceReconcile(d.ctx, req), jobqueue.ErrNothingObserved)
	}
	var n int64
	require.NoError(t, d.crawl.Raw(`SELECT count(*) FROM catalog_commands`).Scan(&n).Error)
	require.Zero(t, n)
}

// Neither reconciliation nor a source stop may overwrite the reason of a
// listing hidden for something else (moderation).
func TestCatalogHides_KeepAModerationHiddenReason(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{MaxFraction: 1, MaxRows: 100})
	d.ingest(t, "r0", "a", "hk-1", "c-mod", time.Now().UTC().Add(-time.Hour))
	d.ingest(t, "r0", "b", "hk-2", "c-live", time.Now().UTC().Add(-time.Hour))
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden=true, hidden_reason='moderation: scam' WHERE canonical_id='c-mod'`).Error)
	d.previousPass(t, time.Now().UTC().Add(-time.Minute))

	runStartedAt := time.Now().UTC()
	d.ingest(t, "r1", "b2", "hk-2", "c-live", time.Now().UTC())
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)
	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	_, reason := d.hidden(t, "c-mod")
	require.Equal(t, "moderation: scam", reason)

	require.NoError(t, d.store.DeactivateSource(d.ctx, "s1", "source stopped"))
	_, reason = d.hidden(t, "c-mod")
	require.Equal(t, "moderation: scam", reason)
	h, reason := d.hidden(t, "c-live")
	require.True(t, h)
	require.Equal(t, "source stopped", reason)
}

// M5: the first complete pass of a source deactivates nothing: a listing must
// be missed by two consecutive complete passes (and be older than the grace
// period), however long ago it was last seen.
func TestReconcileSource_FirstCompletePassDeactivatesNothing(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{MaxFraction: 1, MaxRows: 100})
	d.ingest(t, "r0", "gone", "hk-gone", "c-gone", time.Now().UTC().Add(-90*24*time.Hour))
	runStartedAt := time.Now().UTC()
	d.ingest(t, "r1", "live", "hk-live", "c-live", time.Now().UTC())
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)
	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	h, _ := d.hidden(t, "c-gone")
	require.False(t, h, "one complete pass is not two consecutive misses")

	// The next complete pass also misses it: now it goes.
	time.Sleep(10 * time.Millisecond)
	next := time.Now().UTC()
	d.ingest(t, "r2", "live-2", "hk-live", "c-live", time.Now().UTC())
	d.requestReconcile(t, "r2", next, 1, 1)
	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	h, _ = d.hidden(t, "c-gone")
	require.True(t, h)
}

// M4: the breaker has an absolute floor, so a small source (hide 1 of 2)
// is reconciled instead of parked forever.
func TestReconcileSource_BreakerFloorLetsSmallSourcesReconcile(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{MaxFraction: 0.3, MaxRows: 500, MinRows: 5})
	d.fleet(t, 2, time.Now().UTC().Add(-30*24*time.Hour))
	d.previousPass(t, time.Now().UTC().Add(-time.Hour))
	runStartedAt := time.Now().UTC()
	d.ingest(t, "r1", "seen", "hk-0", "c-0", time.Now().UTC())
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)

	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t), "1 of 2 is below the floor")
	h, _ := d.hidden(t, "c-1")
	require.True(t, h)
}

// M4: in dry-run, a reconcile that would park is recorded done with a note,
// not dead, so dry-run does not flood the dead-command alert.
func TestReconcileSource_DryRunRecordsWouldParkAsDone(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.store.WithReconcilePolicy(jobqueue.ReconcilePolicy{Mode: jobqueue.ReconcileDryRun, MaxFraction: 0.3, MaxRows: 500})
	d.fleet(t, 10, time.Now().UTC().Add(-30*24*time.Hour))
	d.previousPass(t, time.Now().UTC().Add(-time.Hour))
	runStartedAt := time.Now().UTC()
	d.ingest(t, "r1", "seen", "hk-0", "c-0", time.Now().UTC())
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)

	require.Equal(t, jobqueue.CommandDryRun, d.runNextCommand(t))
	require.Equal(t, "done", d.commandStatus(t))
	require.Contains(t, d.commandError(t), "dry-run: would park: would deactivate 9 of 10")
	dead, _, err := d.store.CommandBacklog(d.ctx, time.Hour)
	require.NoError(t, err)
	require.Zero(t, dead)
}

// M4: an operator can force a parked reconcile through (the initial
// backlog clean-up); only one parked reconcile is kept per source.
func TestReconcileSource_ForceOverrideAndParkedDedupe(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{MaxFraction: 0.3, MaxRows: 500})
	d.fleet(t, 10, time.Now().UTC().Add(-30*24*time.Hour))
	d.previousPass(t, time.Now().UTC().Add(-time.Hour))

	park := func(run string) string {
		t.Helper()
		started := time.Now().UTC()
		d.ingest(t, run, "seen-"+run, "hk-0", "c-0", time.Now().UTC())
		d.requestReconcile(t, run, started, 1, 1)
		cmd, err := d.store.ClaimCatalogCommand(d.ctx, "w1", time.Minute)
		require.NoError(t, err)
		out, err := d.store.RunCatalogCommand(d.ctx, *cmd)
		require.NoError(t, err)
		require.Equal(t, jobqueue.CommandParked, out)
		return cmd.ID
	}
	first := park("r1")
	time.Sleep(10 * time.Millisecond)
	second := park("r2")
	require.Equal(t, "superseded", d.statusOf(t, first), "an older parked reconcile of the source is superseded")
	require.Equal(t, "dead", d.statusOf(t, second))
	dead, _, err := d.store.CommandBacklog(d.ctx, time.Hour)
	require.NoError(t, err)
	require.EqualValues(t, 1, dead, "one parked reconcile per source")

	// The operator reviews the crawl and forces it through.
	require.NoError(t, d.store.ForceReconcile(d.ctx, second))
	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	for i := 1; i < 10; i++ {
		h, _ := d.hidden(t, fmt.Sprintf("c-%d", i))
		require.True(t, h)
	}
	h, _ := d.hidden(t, "c-0")
	require.False(t, h)
}

// A forced reconcile bypasses only the breaker: listings still within the
// grace period, or not missed by enough complete passes, stay visible.
func TestReconcileSource_ForceKeepsGraceAndMissedPasses(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour, MaxFraction: 0.3, MaxRows: 500})
	for i := 0; i < 8; i++ { // gone for a month
		d.ingest(t, "r0", fmt.Sprintf("old-%d", i), fmt.Sprintf("hk-%d", i), fmt.Sprintf("c-%d", i), time.Now().UTC().Add(-30*24*time.Hour))
	}
	for i := 8; i < 10; i++ { // missed only recently: inside the grace period
		d.ingest(t, "r0", fmt.Sprintf("old-%d", i), fmt.Sprintf("hk-%d", i), fmt.Sprintf("c-%d", i), time.Now().UTC().Add(-time.Hour))
	}
	d.previousPass(t, time.Now().UTC().Add(-10*time.Minute))
	started := time.Now().UTC()
	d.ingest(t, "r1", "seen", "hk-0", "c-0", time.Now().UTC())
	d.requestReconcile(t, "r1", started, 1, 1)

	cmd, err := d.store.ClaimCatalogCommand(d.ctx, "w1", time.Minute)
	require.NoError(t, err)
	out, err := d.store.RunCatalogCommand(d.ctx, *cmd)
	require.NoError(t, err)
	require.Equal(t, jobqueue.CommandParked, out, "7 of 10 trips the breaker")

	require.NoError(t, d.store.ForceReconcile(d.ctx, cmd.ID))
	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	for i := 1; i < 8; i++ {
		h, _ := d.hidden(t, fmt.Sprintf("c-%d", i))
		require.True(t, h, "c-%d: forced through the breaker", i)
	}
	for _, c := range []string{"c-0", "c-8", "c-9"} {
		h, _ := d.hidden(t, c)
		require.False(t, h, "%s: observed, or inside the grace period, even when forced", c)
	}
}

// pastPass records an earlier complete pass of s1 with the given outcome.
func (d *dualDB) pastPass(t *testing.T, id string, cutoff time.Time, status string, outcome jobqueue.CommandOutcome) {
	t.Helper()
	require.NoError(t, d.crawl.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at, status, outcome, created_at)
		VALUES (?, 'reconcile_source', 's1', ?, ?, ?, ?)`, id, cutoff, status, string(outcome), cutoff).Error)
}

// A clean-up the breaker holds back goes through for the listings missed by
// complete passes on 7 separate days; nothing less counts.
func TestReconcileSource_ConfirmedMissingPassesTheBreaker(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name    string
		passes  func(d *dualDB, t *testing.T)
		goneFor time.Duration
		outcome jobqueue.CommandOutcome
	}{
		{"complete passes on 7 days", func(d *dualDB, t *testing.T) {
			for i := 1; i <= 8; i++ {
				d.pastPass(t, fmt.Sprintf("p%d", i), now.Add(-time.Duration(i)*day), "superseded", jobqueue.CommandParked)
			}
		}, 20 * day, jobqueue.CommandApplied},
		{"gone for less than 7 days", func(d *dualDB, t *testing.T) {
			for i := 1; i <= 8; i++ {
				d.pastPass(t, fmt.Sprintf("p%d", i), now.Add(-time.Duration(i)*day), "superseded", jobqueue.CommandParked)
			}
		}, 5 * day, jobqueue.CommandParked},
		{"many passes on few days", func(d *dualDB, t *testing.T) {
			for i := 1; i <= 5; i++ {
				for j := 0; j < 3; j++ {
					d.pastPass(t, fmt.Sprintf("p%d-%d", i, j), now.Add(-time.Duration(i)*day-time.Duration(j)*time.Second), "superseded", jobqueue.CommandParked)
				}
			}
		}, 20 * day, jobqueue.CommandParked},
		{"an outage between two passes", func(d *dualDB, t *testing.T) {
			d.pastPass(t, "p1", now.Add(-day), "superseded", jobqueue.CommandParked)
			d.pastPass(t, "p12", now.Add(-12*day), "done", jobqueue.CommandApplied)
		}, 20 * day, jobqueue.CommandParked},
		{"aborted passes and failed, empty or cut-short crawls", func(d *dualDB, t *testing.T) {
			d.pastPass(t, "p1", now.Add(-day), "superseded", jobqueue.CommandParked)
			for i := 2; i <= 10; i++ {
				at := now.Add(-time.Duration(i) * day)
				d.pastPass(t, fmt.Sprintf("p%d", i), at, "superseded", jobqueue.CommandAborted)
				d.crawlRun(t, "s1", domain.CrawlRunFailed, at, 5)
				d.crawlRun(t, "s1", domain.CrawlRunCompleted, at, 0)
				d.crawlRunTruncated(t, "s1", at, 5, "page_cap")
			}
		}, 20 * day, jobqueue.CommandParked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDualDB(t)
			d.addSource(t, "s1", domain.SourceActive)
			d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour})
			d.fleet(t, 10, now.Add(-tc.goneFor))
			tc.passes(d, t)
			d.ingest(t, "r1", "seen", "hk-0", "c-0", time.Now().UTC())
			d.requestReconcile(t, "r1", now, 1, 1)
			require.Equal(t, tc.outcome, d.runNextCommand(t))
			h, _ := d.hidden(t, "c-9")
			require.Equal(t, tc.outcome == jobqueue.CommandApplied, h)
			h, _ = d.hidden(t, "c-0")
			require.False(t, h, "still on the board")
		})
	}
}

// Only the listings missing for the whole 7 days go: the ones that left later
// stay held back, and so does anything past the row limit.
func TestReconcileSource_ConfirmedMissingKeepsTheRestParked(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour, MaxRows: 3})
	now := time.Now().UTC()
	for i := 0; i < 5; i++ {
		d.ingest(t, "r0", fmt.Sprintf("old-%d", i), fmt.Sprintf("hk-old-%d", i), fmt.Sprintf("c-old-%d", i), now.Add(-time.Duration(30-i)*day))
		d.ingest(t, "r0", fmt.Sprintf("new-%d", i), fmt.Sprintf("hk-new-%d", i), fmt.Sprintf("c-new-%d", i), now.Add(-4*day))
	}
	for i := 1; i <= 8; i++ {
		d.pastPass(t, fmt.Sprintf("p%d", i), now.Add(-time.Duration(i)*day), "superseded", jobqueue.CommandParked)
	}
	d.requestReconcile(t, "r1", now, 1, 1)
	require.Equal(t, jobqueue.CommandParked, d.runNextCommand(t))
	require.Contains(t, d.commandError(t), "would deactivate 10 of 10 active listings; hid the 3 missing for 7 days")
	for i, want := range []bool{true, true, true, false, false} {
		h, _ := d.hidden(t, fmt.Sprintf("c-old-%d", i))
		require.Equal(t, want, h, "c-old-%d: at most the row limit per pass, oldest first", i)
		h, _ = d.hidden(t, fmt.Sprintf("c-new-%d", i))
		require.False(t, h, "c-new-%d left only 4 days ago", i)
	}
}

// A pass that settles the board closes the park an earlier pass left; a dead
// command of another kind, source or outcome stays for the operator.
func TestReconcileSource_SuccessClearsOlderPark(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour})
	now := time.Now().UTC()
	d.pastPass(t, "parked", now.Add(-3*day), "dead", jobqueue.CommandParked)
	d.pastPass(t, "failed", now.Add(-3*day), "dead", "")
	d.pastPass(t, "newer", now.Add(time.Hour), "dead", jobqueue.CommandParked)
	require.NoError(t, d.crawl.Exec(`INSERT INTO catalog_commands (id, kind, source_id, cutoff_at, status, outcome)
		VALUES ('other', 'reconcile_source', 's2', ?, 'dead', 'parked')`, now.Add(-3*day)).Error)
	d.ingest(t, "r1", "live", "hk-live", "c-live", time.Now().UTC())
	d.requestReconcile(t, "r1", now, 1, 1)
	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	require.Equal(t, "superseded", d.statusOf(t, "parked"))
	for _, id := range []string{"failed", "newer", "other"} {
		require.Equal(t, "dead", d.statusOf(t, id), id)
	}
}

// A listing a parked pass saw but could not store counts as seen that day:
// it is not missing in the passes after it.
func TestReconcileSource_ParkedPassKeepsWhatItSaw(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour})
	now := time.Now().UTC()
	d.fleet(t, 10, now.Add(-20*day))
	d.previousPass(t, now.Add(-3*day))
	require.NoError(t, d.crawlStore().RecordUnobserved(d.ctx, "r1", "s1", []jobqueue.UnobservedListing{{ExternalID: "old-3"}}))
	d.requestReconcile(t, "r1", now, 1, 1)
	require.Equal(t, jobqueue.CommandParked, d.runNextCommand(t))
	require.WithinDuration(t, now, d.lastSeen(t, "old-3"), time.Second)
	require.WithinDuration(t, now.Add(-20*day), d.lastSeen(t, "old-4"), time.Second)
}
