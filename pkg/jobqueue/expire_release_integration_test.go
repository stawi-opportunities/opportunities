//go:build integration

package jobqueue_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// An operator release expires a source the breaker parked, with the
// staleness rules still deciding which listings go; a release while expiry
// is not enforcing is refused.
func TestReleaseExpiry_BypassesTheBreakerOnly(t *testing.T) {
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
	require.True(t, d.expire(t, jobqueue.ExpiryPolicy{})["s1"].Parked)

	_, err := d.store.ReleaseExpiry(d.ctx, "s1", jobqueue.ExpiryPolicy{Mode: jobqueue.ReconcileDryRun}, now)
	require.ErrorIs(t, err, jobqueue.ErrReleaseNeedsEnforce)

	res, err := d.store.ReleaseExpiry(d.ctx, "s1", jobqueue.ExpiryPolicy{}, now)
	require.NoError(t, err)
	require.False(t, res.Parked)
	require.EqualValues(t, 8, res.Expired, "only the stale listings are hidden")
	var visible int64
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunities WHERE NOT hidden`).Scan(&visible).Error)
	require.EqualValues(t, 2, visible, "fresh listings stay")
}

func TestListCatalogCommands(t *testing.T) {
	d := newDualDB(t)
	require.NoError(t, d.crawl.Exec(`INSERT INTO catalog_commands (id, kind, source_id, status) VALUES
		('a','reconcile_source','s1','dead'), ('b','deactivate_source','s1','dead'), ('c','reconcile_source','s2','done')`).Error)
	cmds, err := d.store.ListCatalogCommands(d.ctx, "dead", "reconcile_source", 0)
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	require.Equal(t, "a", cmds[0].ID)
	one, err := d.store.CatalogCommandByID(d.ctx, "c")
	require.NoError(t, err)
	require.Equal(t, "done", one.Status)
	missing, err := d.store.CatalogCommandByID(d.ctx, "zzz")
	require.NoError(t, err)
	require.Nil(t, missing)
}

// The preview measures like a dry-run sweep but takes no sweep lease (a
// preview never makes the worker skip a source) and changes nothing.
func TestPreviewExpiry_ReadOnlyAndLockFree(t *testing.T) {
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

	// Another worker holds the source's sweep lease (a running sweep).
	require.NoError(t, d.product.Exec(`INSERT INTO source_sweep_leases (source_id, owner, expires_at)
		VALUES (?, ?, now() + interval '5 minutes')`, "s1", "other-worker").Error)
	t.Cleanup(func() { _ = d.product.Exec(`DELETE FROM source_sweep_leases WHERE source_id = ?`, "s1").Error })

	res, err := d.store.PreviewExpiry(d.ctx, jobqueue.ExpiryPolicy{}, now)
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.EqualValues(t, 8, res[0].WouldExpire)
	require.True(t, res[0].Parked, "8 of 10 is over the breaker")
	require.False(t, res[0].Skipped)
	var hidden int64
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunities WHERE hidden`).Scan(&hidden).Error)
	require.Zero(t, hidden)
}
