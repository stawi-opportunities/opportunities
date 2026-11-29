//go:build integration

package jobqueue_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// crawlStore is the queue handle the crawler holds: the crawl DB only.
func (d *dualDB) crawlStore() *jobqueue.Store {
	return jobqueue.NewProducer(func(context.Context, bool) *gorm.DB { return d.crawl }, 0)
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

// F26: a completed full crawl reconciles the source's listings on the
// product database. The crawler (crawl DB only) records the request; the
// dual-DB worker applies it: listings the crawl did not observe are
// deactivated and hidden, listings it observed stay visible.
func TestReconcileSource_DeactivatesUnseenListings_OnProductDB(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)

	// First full crawl: two listings.
	d.complete(t, d.enqueueAndClaim(t, "s1", "job-gone", "gone-1"), "c-gone", "job-gone")
	d.complete(t, d.enqueueAndClaim(t, "s1", "job-live", "live-1"), "c-live", "job-live")

	// Second full crawl starts; only job-live is still on the board.
	runStartedAt := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	d.complete(t, d.enqueueAndClaim(t, "s1", "job-live", "live-2"), "c-live", "job-live")

	// The crawler, holding only the crawl DB, requests the reconciliation.
	require.NoError(t, d.crawlStore().RequestSourceReconcile(d.ctx, "s1", runStartedAt))

	// Nothing touches the catalog until the worker applies the command.
	h, _ := d.hidden(t, "c-gone")
	require.False(t, h)

	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))

	h, reason := d.hidden(t, "c-gone")
	require.True(t, h, "a listing the full crawl did not observe is hidden")
	require.Equal(t, "not observed in latest full crawl", reason)
	h, _ = d.hidden(t, "c-live")
	require.False(t, h, "a listing the full crawl observed stays visible")

	var active bool
	require.NoError(t, d.product.Raw(`SELECT active FROM opportunity_sources WHERE canonical_id='c-gone'`).Row().Scan(&active))
	require.False(t, active, "its lineage is deactivated")
	require.Equal(t, "done", d.commandStatus(t))
	require.False(t, d.crawl.Migrator().HasTable("opportunities"), "the crawl DB never received catalog tables")

	// A later crawl that observes the listing again re-shows it.
	d.complete(t, d.enqueueAndClaim(t, "s1", "job-gone", "gone-2"), "c-gone", "job-gone")
	h, _ = d.hidden(t, "c-gone")
	require.False(t, h)
}

// Ingest work of the crawl that was still queued when the run completed must
// land before the reconciliation, or its listings would be hidden until the
// worker caught up.
func TestReconcileSource_DefersUntilTheCrawlsIngestDrains(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.complete(t, d.enqueueAndClaim(t, "s1", "job-1", "a"), "c1", "job-1")

	runStartedAt := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	queued := d.enqueueAndClaim(t, "s1", "job-1", "b") // observed by this crawl, not yet processed
	require.NoError(t, d.crawlStore().RequestSourceReconcile(d.ctx, "s1", runStartedAt))

	require.Equal(t, jobqueue.CommandDeferred, d.runNextCommand(t))
	h, _ := d.hidden(t, "c1")
	require.False(t, h, "a deferred reconciliation hides nothing")

	d.complete(t, queued, "c1", "job-1")
	require.NoError(t, d.crawl.Exec(`UPDATE catalog_commands SET available_at=now()`).Error)
	require.Equal(t, jobqueue.CommandApplied, d.runNextCommand(t))
	h, _ = d.hidden(t, "c1")
	require.False(t, h, "the listing the crawl observed stays visible")
}

// A stopped source's listings are all hidden by its deactivation; a pending
// reconciliation for it has nothing left to do.
func TestReconcileSource_SupersededWhenSourceStopped(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.complete(t, d.enqueueAndClaim(t, "s1", "job-1", "a"), "c1", "job-1")
	require.NoError(t, d.crawlStore().RequestSourceReconcile(d.ctx, "s1", time.Now().UTC()))
	d.setStatus(t, "s1", domain.SourceDisabled)

	require.Equal(t, jobqueue.CommandSuperseded, d.runNextCommand(t))
}
