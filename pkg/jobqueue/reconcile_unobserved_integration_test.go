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

// The reviewer's case: five records of one API page share its URL. One
// refused record identifies its own listing by external id and keeps it;
// the shared page URL identifies no listing, so the other four, gone from
// the board, still come down.
func TestReconcileSource_SharedPageURLShieldsNothing(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour, MaxFraction: 1, MaxRows: 100})
	long := time.Now().UTC().Add(-72 * time.Hour)
	const page = "https://api.test/jobs?page=1"
	for _, id := range []string{"api-a", "api-b", "api-c", "api-d", "api-e"} {
		d.ingestAt(t, "r0", id, "c-"+id, page, long)
	}
	d.previousPass(t, time.Now().UTC().Add(-60*time.Hour))
	started := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	d.ingestAt(t, "r1", "live", "c-live", "", time.Now().UTC())

	out := d.reconcileWith(t, started, jobqueue.UnobservedListing{ExternalID: "api-a", SourceURL: page, Reason: jobqueue.UnobservedRejected})
	require.Equal(t, jobqueue.CommandApplied, out)
	h, _ := d.hidden(t, "c-api-a")
	require.False(t, h, "the refused record's own listing is kept")
	for _, id := range []string{"api-b", "api-c", "api-d", "api-e"} {
		h, _ := d.hidden(t, "c-"+id)
		require.True(t, h, "%s: the shared page URL does not shield it", id)
	}
}

// A dry-run (or parked) reconcile changes nothing: the matched lineage is
// counted as seen in the measurement but its last_seen_at is not written.
func TestReconcileSource_DryRunObservesWithoutWriting(t *testing.T) {
	d := newDualDB(t)
	started := d.setupUnobserved(t, true)
	before := d.lastSeen(t, "held-ext")
	d.store.WithReconcilePolicy(jobqueue.ReconcilePolicy{Mode: jobqueue.ReconcileDryRun, Grace: 48 * time.Hour, MaxFraction: 1, MaxRows: 100})
	out := d.reconcileWith(t, started, jobqueue.UnobservedListing{ExternalID: "held-ext", Reason: jobqueue.UnobservedRejected})
	require.Equal(t, jobqueue.CommandDryRun, out)
	require.True(t, d.lastSeen(t, "held-ext").Equal(before), "a dry-run writes nothing")
	var note string
	require.NoError(t, d.crawl.Raw(`SELECT last_error FROM catalog_commands WHERE outcome = 'dry_run' AND run_id = 'r1'`).Row().Scan(&note))
	require.Contains(t, note, "would deactivate 2 of", "held-page and gone; held-ext counts as seen")
}

// A reconcile of a run older than the unobserved listings' retention
// window is aborted rather than applied without them.
func TestReconcileSource_OldRunAborts(t *testing.T) {
	d := newDualDB(t)
	d.setupUnobserved(t, true)
	out := d.reconcileWith(t, time.Now().UTC().Add(-jobqueue.MaxUnobservedRunAge-time.Hour))
	require.Equal(t, jobqueue.CommandAborted, out)
	h, _ := d.hidden(t, "c-gone")
	require.False(t, h)
}

// A refused listing whose external id is the connector's fallback (its page
// URL, as the sitemap connector sets) has only its page as identity: while
// some listing the reconcile would take down has no page URL recorded, it
// refuses the reconcile; once they all do, it does not block.
func TestReconcileSource_FallbackExternalIDGoesThroughTheLegacyGuard(t *testing.T) {
	item := jobqueue.UnobservedListing{ExternalID: "https://board.test/job/x", SourceURL: "https://board.test/job/x",
		Reason: jobqueue.UnobservedRejected}
	t.Run("legacy lineage: aborted", func(t *testing.T) {
		d := newDualDB(t)
		started := d.setupUnobserved(t, false)
		require.Equal(t, jobqueue.CommandAborted, d.reconcileWith(t, started, item))
	})
	t.Run("page URLs recorded: applied", func(t *testing.T) {
		d := newDualDB(t)
		started := d.setupUnobserved(t, true)
		require.Equal(t, jobqueue.CommandApplied, d.reconcileWith(t, started, item))
		h, _ := d.hidden(t, "c-gone")
		require.True(t, h)
	})
}

// A page the source's explicit detail pattern rules out cannot be a
// listing: it does not trip the legacy guard.
func TestReconcileSource_NotDetailPageIsIgnored(t *testing.T) {
	d := newDualDB(t)
	started := d.setupUnobserved(t, false)
	out := d.reconcileWith(t, started, jobqueue.UnobservedListing{SourceURL: "https://board.test/jobs/?page=2", NotDetail: true,
		Reason: jobqueue.UnobservedUnusable})
	require.Equal(t, jobqueue.CommandApplied, out)
}

// The reviewer's case: a refused recipe listing with no external id of its
// own falls back to its apply URL, a generic careers page several held
// listings carry. It names none of them, so it is not "never held": with
// held listings lacking a page URL it refuses the reconcile, and the live
// legacy listing is not taken down. Once every listing has its page URL,
// its unmatched page proves it is none of them.
func TestReconcileSource_SharedApplyURLIsNotNeverHeld(t *testing.T) {
	const careers = "https://acme.test/careers"
	setup := func(t *testing.T, withPages bool) (*dualDB, time.Time) {
		d := newDualDB(t)
		d.addSource(t, "s1", domain.SourceActive)
		d.enforce(jobqueue.ReconcilePolicy{Grace: 48 * time.Hour, MaxFraction: 1, MaxRows: 100})
		long := time.Now().UTC().Add(-72 * time.Hour)
		for _, id := range []string{"legacy-a", "legacy-b"} {
			page := ""
			if withPages {
				page = "https://board.test/job/" + id
			}
			item := d.enqueueForRun(t, "r0", id, "hk-"+id)
			_, err := d.store.Complete(d.ctx, item, jobqueue.Canonical{
				CandidateID: "c-" + id, HardKey: "hk-" + id, Kind: "job", SourceID: "s1", ExternalID: id,
				Title: "Engineer", ApplyURL: careers, SourceURL: page, SeenAt: long, Attributes: map[string]any{},
			})
			require.NoError(t, err)
		}
		d.previousPass(t, time.Now().UTC().Add(-60*time.Hour))
		started := time.Now().UTC()
		time.Sleep(10 * time.Millisecond)
		d.ingestAt(t, "r1", "live", "c-live", "https://board.test/job/live", time.Now().UTC())
		return d, started
	}
	refused := jobqueue.UnobservedListing{ExternalID: careers, ApplyURL: careers, SourceURL: "https://board.test/job/legacy-a",
		Reason: jobqueue.UnobservedRejected}

	t.Run("legacy lineage: aborted", func(t *testing.T) {
		d, started := setup(t, false)
		require.Equal(t, jobqueue.CommandAborted, d.reconcileWith(t, started, refused))
		h, _ := d.hidden(t, "c-legacy-a")
		require.False(t, h, "the live legacy listing is not taken down")
	})
	t.Run("no page URL to tell them apart: aborted", func(t *testing.T) {
		d, started := setup(t, true)
		noPage := refused
		noPage.SourceURL = ""
		require.Equal(t, jobqueue.CommandAborted, d.reconcileWith(t, started, noPage))
	})
	t.Run("page URL recorded: its own page decides", func(t *testing.T) {
		d, started := setup(t, true)
		require.Equal(t, jobqueue.CommandApplied, d.reconcileWith(t, started, refused))
		h, _ := d.hidden(t, "c-legacy-a")
		require.False(t, h, "its page URL names legacy-a, which is kept")
		h, _ = d.hidden(t, "c-legacy-b")
		require.True(t, h)
	})
}

// A worker that starts before the setup Job has added
// opportunity_sources.source_url keeps ingesting (the page URL is not
// written) instead of dead-lettering every item.
func TestCompleteIngest_ToleratesMissingSourceURLColumn(t *testing.T) {
	d := newDualDB(t)
	d.addSource(t, "s1", domain.SourceActive)
	has, err := d.store.DetectLineageColumns(d.ctx)
	require.NoError(t, err)
	require.True(t, has)

	require.NoError(t, d.product.Exec(`ALTER TABLE opportunity_sources DROP COLUMN source_url`).Error)
	has, err = d.store.DetectLineageColumns(d.ctx)
	require.NoError(t, err)
	require.False(t, has)
	d.ingestAt(t, "r1", "x", "c-x", "https://board.test/job/x", time.Now().UTC())
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunity_sources WHERE source_id = 's1' AND external_id = 'x'`),
		"the listing is stored")
}
