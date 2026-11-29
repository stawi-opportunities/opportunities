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

// enforce switches the worker's store to enforcing reconciliation (the
// default is dry-run).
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

	runStartedAt := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	d.ingest(t, "r1", "live-b", "hk-live", "c-live", time.Now().UTC())
	d.requestReconcile(t, "r1", runStartedAt, 1, 1)

	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))

	h, reason := d.hidden(t, "c-gone-long")
	require.True(t, h, "unseen for longer than the grace period: hidden")
	require.Equal(t, "not observed in latest full crawl", reason)
	h, _ = d.hidden(t, "c-gone-recent")
	require.False(t, h, "missed once, within the grace period: still visible")
	h, _ = d.hidden(t, "c-live")
	require.False(t, h, "observed by the crawl: visible")
	require.False(t, d.crawl.Migrator().HasTable("opportunities"), "the crawl DB never received catalog tables")

	// A later crawl that observes it again re-shows it.
	d.ingest(t, "r2", "gone-long-2", "hk-gone-long", "c-gone-long", time.Now().UTC())
	h, _ = d.hidden(t, "c-gone-long")
	require.False(t, h)
}

// The default policy is dry-run: the reconcile reports what it would
// deactivate and changes nothing.
func TestReconcileSource_DefaultDryRunChangesNothing(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.fleet(t, 5, time.Now().UTC().Add(-30*24*time.Hour))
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
