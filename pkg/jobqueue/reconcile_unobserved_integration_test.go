//go:build integration

package jobqueue_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// ingestAt is ingest with the board page the listing was read from
// (opportunity_sources.source_url); an empty page leaves it null, as rows
// written before the column existed.
func (d *dualDB) ingestAt(t *testing.T, runID, external, canonical, page string, seenAt time.Time) {
	t.Helper()
	item := d.enqueueForRun(t, runID, external, "hk-"+external)
	_, err := d.store.Complete(d.ctx, item, jobqueue.Canonical{
		CandidateID: canonical, HardKey: "hk-" + external, Kind: "job", SourceID: "s1",
		ExternalID: external, Title: "Engineer", ApplyURL: "https://x.test/" + external, SourceURL: page,
		SeenAt: seenAt, Attributes: map[string]any{},
	})
	require.NoError(t, err)
}

func (d *dualDB) lastSeen(t *testing.T, external string) time.Time {
	t.Helper()
	var at time.Time
	require.NoError(t, d.product.Raw(`SELECT last_seen_at FROM opportunity_sources WHERE source_id = 's1' AND external_id = ?`, external).
		Row().Scan(&at))
	return at
}

// reconcileWith records the run r1's unobserved listings and a complete
// pass of it, and applies the reconcile.
func (d *dualDB) reconcileWith(t *testing.T, started time.Time, unobserved ...jobqueue.UnobservedListing) jobqueue.CommandOutcome {
	t.Helper()
	require.NoError(t, d.crawlStore().RecordUnobserved(d.ctx, "r1", "s1", unobserved))
	// Recording again (a resumed slice reading the page anew) is harmless.
	require.NoError(t, d.crawlStore().RecordUnobserved(d.ctx, "r1", "s1", unobserved))
	d.requestReconcile(t, "r1", started, 1, 1)
	return d.runNextCommand(t)
}

// setup seeds s1 with a live listing observed by r1 and listings unseen
// since 72h; withPages gives every lineage its board page.
func (d *dualDB) setupUnobserved(t *testing.T, withPages bool) time.Time {
	t.Helper()
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour, MaxFraction: 1, MaxRows: 100})
	long := time.Now().UTC().Add(-72 * time.Hour)
	page := func(p string) string {
		if withPages {
			return "https://board.test/job/" + p
		}
		return ""
	}
	d.ingestAt(t, "r0", "held-ext", "c-held-ext", page("held-ext"), long)
	d.ingestAt(t, "r0", "held-page", "c-held-page", page("held-page"), long)
	d.ingestAt(t, "r0", "gone", "c-gone", page("gone"), long)
	d.previousPass(t, time.Now().UTC().Add(-60*time.Hour))
	started := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	d.ingestAt(t, "r1", "live", "c-live", page("live"), time.Now().UTC())
	return started
}

// A held listing the crawl saw but could not store (refused, or its page a
// challenge page) is matched by external_id, apply_url or page URL and
// counted as observed: the reconcile keeps it and still takes down what
// the crawl truly did not see.
func TestReconcileSource_UnobservedHeldListingsAreKept(t *testing.T) {
	d := newDualDB(t)
	started := d.setupUnobserved(t, true)

	out := d.reconcileWith(t, started,
		jobqueue.UnobservedListing{ExternalID: "held-ext", Reason: jobqueue.UnobservedRejected},
		jobqueue.UnobservedListing{SourceURL: "https://board.test/job/held-page", Reason: jobqueue.UnobservedUnusable},
	)
	require.Equal(t, jobqueue.CommandApplied, out)
	for _, c := range []string{"c-held-ext", "c-held-page", "c-live"} {
		h, _ := d.hidden(t, c)
		require.False(t, h, "%s is kept", c)
	}
	h, _ := d.hidden(t, "c-gone")
	require.True(t, h, "a listing the crawl did not see at all still goes")
	require.False(t, d.lastSeen(t, "held-ext").Before(started.Truncate(time.Millisecond)), "the matched lineage counts as observed by the run")
}

// A page that matches no held listing, when every listing the reconcile
// could take down has its page URL recorded, was never held: one
// persistently unreadable posting does not block the board's reconcile.
// So does a refused listing with an external id that matches none.
func TestReconcileSource_UnmatchedUnobservedDoesNotBlock(t *testing.T) {
	d := newDualDB(t)
	started := d.setupUnobserved(t, true)
	out := d.reconcileWith(t, started,
		jobqueue.UnobservedListing{SourceURL: "https://board.test/job/never-held", Reason: jobqueue.UnobservedUnusable},
		jobqueue.UnobservedListing{ExternalID: "never-held", Reason: jobqueue.UnobservedRejected},
	)
	require.Equal(t, jobqueue.CommandApplied, out)
	h, _ := d.hidden(t, "c-gone")
	require.True(t, h)
}

// The reconcile is refused (nothing hidden) when an unobserved listing
// could be a held listing it cannot match: a page with no match while some
// listing it would take down has no page URL recorded yet, or a listing
// with no identity at all.
func TestReconcileSource_AmbiguousUnobservedAborts(t *testing.T) {
	cases := []struct {
		name      string
		withPages bool
		item      jobqueue.UnobservedListing
	}{
		{"unmatched page, legacy lineage", false, jobqueue.UnobservedListing{SourceURL: "https://board.test/job/x", Reason: jobqueue.UnobservedUnusable}},
		{"no identity", true, jobqueue.UnobservedListing{Reason: jobqueue.UnobservedRejected}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDualDB(t)
			started := d.setupUnobserved(t, tc.withPages)
			require.Equal(t, jobqueue.CommandAborted, d.reconcileWith(t, started, tc.item))
			for _, c := range []string{"c-held-ext", "c-held-page", "c-gone"} {
				h, _ := d.hidden(t, c)
				require.False(t, h, "%s: nothing is hidden", c)
			}
		})
	}
}

// Legacy lineage still matches by external_id or apply_url, so a refused
// listing of it does not block.
func TestReconcileSource_LegacyLineageMatchesByApplyURL(t *testing.T) {
	d := newDualDB(t)
	started := d.setupUnobserved(t, false)
	out := d.reconcileWith(t, started,
		jobqueue.UnobservedListing{ApplyURL: "https://x.test/held-page", SourceURL: "https://board.test/job/held-page", Reason: jobqueue.UnobservedRejected})
	require.Equal(t, jobqueue.CommandApplied, out)
	h, _ := d.hidden(t, "c-held-page")
	require.False(t, h)
	h, _ = d.hidden(t, "c-gone")
	require.True(t, h)
}
