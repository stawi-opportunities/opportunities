package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

type recordingReconciler struct {
	mu    sync.Mutex
	calls []jobqueue.ReconcileRequest
}

func (r *recordingReconciler) RequestSourceReconcile(_ context.Context, req jobqueue.ReconcileRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, req)
	return nil
}

// reportingIterator is an exhaustible iterator that reports completeness.
type reportingIterator struct {
	exhaustibleIterator
	complete bool
	reason   string
}

func (it *reportingIterator) Completeness() (bool, string) { return it.complete, it.reason }

// acceptAllFrontier is a frontier that takes every URL.
type acceptAllFrontier struct{ frontier.Frontier }

func (acceptAllFrontier) Enqueue(_ context.Context, urls []frontier.URL) ([]frontier.EnqueueResult, error) {
	out := make([]frontier.EnqueueResult, len(urls))
	for i := range out {
		out[i].Inserted = true
	}
	return out, nil
}

// F26: a run reconciles its source only when its pass was provably
// complete: the iterator vouches for a natural end with nothing truncated,
// the run observed listings, and the source is not a frontier source (its
// runs only discover URLs). The request carries the run's start as the
// cutoff, its id and its totals; the worker applies it on the product DB.
func TestCrawlRequest_ReconcileOnlyAfterACompletePass(t *testing.T) {
	complete := func() connectors.CrawlIterator {
		return &reportingIterator{exhaustibleIterator: exhaustibleIterator{pagedIterator{pages: 1}}, complete: true}
	}
	cases := []struct {
		name     string
		iter     func() connectors.CrawlIterator
		frontier bool
		found    int
		emitted  int
		want     bool
	}{
		{name: "complete pass with listings: reconcile", iter: complete, found: 40, emitted: 38, want: true},
		{name: "truncated pass: no reconcile", iter: func() connectors.CrawlIterator {
			return &reportingIterator{exhaustibleIterator: exhaustibleIterator{pagedIterator{pages: 1}}, reason: "max_pages"}
		}, found: 40, emitted: 38},
		{name: "connector cannot tell: no reconcile", iter: func() connectors.CrawlIterator {
			return &exhaustibleIterator{pagedIterator{pages: 1}}
		}, found: 40, emitted: 38},
		{name: "complete but nothing found (blocked or empty page): no reconcile", iter: complete},
		{name: "found but nothing emitted: no reconcile", iter: complete, found: 40},
		{name: "frontier discovery: no reconcile", iter: complete, frontier: true, found: 40, emitted: 38},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-reconcile-test"), frametests.WithNoopDriver())
			defer svc.Stop(ctx)

			src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test",
				Kinds: []string{"job"}, FrontierEnabled: tc.frontier}
			src.ID = "src-1"
			reg := connectors.NewRegistry()
			reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: tc.iter})
			// Earlier slices of the run found and emitted the listings.
			runs := &recordingRuns{startFound: tc.found, startEmitted: tc.emitted}
			rec := &recordingReconciler{}
			deps := CrawlRequestDeps{
				Svc:        svc,
				Sources:    &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry:   reg,
				RunRepo:    runs,
				Reconciler: rec,
			}
			if tc.frontier {
				deps.Frontier = acceptAllFrontier{}
			}
			h := NewCrawlRequestHandler(deps)
			body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
			}))
			require.NoError(t, err)
			raw := json.RawMessage(body)
			require.NoError(t, h.Execute(ctx, &raw))

			require.Equal(t, 1, runs.completes)
			if !tc.want {
				require.Empty(t, rec.calls)
				return
			}
			require.Len(t, rec.calls, 1)
			got := rec.calls[0]
			require.Equal(t, src.ID, got.SourceID)
			require.Equal(t, "run-1", got.RunID)
			require.Equal(t, runs.startedAt, got.CrawlStartedAt, "cutoff is the run's start")
			require.Equal(t, tc.found, got.JobsFound)
			require.Equal(t, tc.emitted, got.JobsEmitted)
		})
	}
}

// itemIterator is a one-page, complete iterator yielding the given items.
type itemIterator struct {
	reportingIterator
	items []domain.ExternalOpportunity
}

func (it *itemIterator) Items() []domain.ExternalOpportunity { return it.items }

// recordingUnobserved records RecordUnobserved calls; err fails them.
type recordingUnobserved struct {
	mu    sync.Mutex
	calls [][]jobqueue.UnobservedListing
	runs  []string
	err   error
}

func (r *recordingUnobserved) RecordUnobserved(_ context.Context, runID, _ string, items []jobqueue.UnobservedListing) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.runs = append(r.runs, runID)
	r.calls = append(r.calls, items)
	return nil
}

// unusableIterator also reports unusable detail pages.
type unusableIterator struct {
	itemIterator
	unusable []connectors.UnusablePage
}

func (it *unusableIterator) UnusablePages() []connectors.UnusablePage { return it.unusable }

// A listing the board shows but the run could not store (the accept gate
// refused it, or its page gave nothing usable) is recorded for the run's
// reconcile, which keeps a held listing it matches; it no longer switches
// reconcile off for the whole board. The incremental cutoff keeps moving.
// Without a recorder the pass is not reconciled. A failed record fails the
// slice, so the page is read again rather than its listings lost.
func TestCrawlRequest_UnobservedListings(t *testing.T) {
	kinds, err := opportunity.LoadFromDir("../../../definitions/opportunity-kinds")
	require.NoError(t, err)
	rejected := domain.ExternalOpportunity{Kind: "job", ExternalID: "ext-1", ApplyURL: "https://jobs.example.test/apply/1",
		SourceURL: "https://jobs.example.test/job/1"}
	cases := []struct {
		name          string
		items         []domain.ExternalOpportunity
		unusable      []connectors.UnusablePage
		reason        string // connector completeness reason ("" = complete)
		startRejected int
		noRecorder    bool
		recordErr     error
		progressErr   error
		wantRecorded  []jobqueue.UnobservedListing
		wantTruncated string
		wantReconcile bool
		wantFail      bool
	}{
		{
			name: "rejected listing recorded; the pass reconciles", items: []domain.ExternalOpportunity{rejected},
			wantRecorded: []jobqueue.UnobservedListing{{ExternalID: "ext-1", ApplyURL: "https://jobs.example.test/apply/1",
				SourceURL: "https://jobs.example.test/job/1", Reason: jobqueue.UnobservedRejected}},
			wantReconcile: true,
		},
		{
			name:     "unusable pages recorded; the pass reconciles",
			unusable: []connectors.UnusablePage{{URL: "https://jobs.example.test/job/2"}, {URL: "https://jobs.example.test/jobs/?page=2", NotDetail: true}},
			wantRecorded: []jobqueue.UnobservedListing{
				{SourceURL: "https://jobs.example.test/job/2", Reason: jobqueue.UnobservedUnusable},
				{SourceURL: "https://jobs.example.test/jobs/?page=2", NotDetail: true, Reason: jobqueue.UnobservedUnusable},
			},
			wantReconcile: true,
		},
		{
			name: "incremental pass with a rejection keeps its cutoff moving", items: []domain.ExternalOpportunity{rejected},
			reason:        connectors.Incremental,
			wantRecorded:  []jobqueue.UnobservedListing{{ExternalID: "ext-1", ApplyURL: "https://jobs.example.test/apply/1", SourceURL: "https://jobs.example.test/job/1", Reason: jobqueue.UnobservedRejected}},
			wantTruncated: connectors.Incremental,
		},
		{name: "no recorder: not reconciled", items: []domain.ExternalOpportunity{rejected}, noRecorder: true, wantTruncated: TruncatedItemsRejected},
		{name: "no recorder, rejected in an earlier slice: not reconciled", startRejected: 1, noRecorder: true, wantTruncated: TruncatedItemsRejected},
		{name: "record fails: the slice fails", items: []domain.ExternalOpportunity{rejected}, recordErr: errors.New("db down"), wantFail: true},
		{
			name: "lease lost after the page: the rejection is already recorded", items: []domain.ExternalOpportunity{rejected},
			progressErr:  repository.ErrRunLeaseLost,
			wantRecorded: []jobqueue.UnobservedListing{{ExternalID: "ext-1", ApplyURL: "https://jobs.example.test/apply/1", SourceURL: "https://jobs.example.test/job/1", Reason: jobqueue.UnobservedRejected}},
			wantFail:     true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-unobserved-test"), frametests.WithNoopDriver())
			defer svc.Stop(ctx)

			src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test",
				Kinds: []string{"job"}}
			src.ID = "src-1"
			reg := connectors.NewRegistry()
			reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
				return &unusableIterator{itemIterator: itemIterator{reportingIterator: reportingIterator{
					exhaustibleIterator: exhaustibleIterator{pagedIterator{pages: 1}}, complete: tc.reason == "", reason: tc.reason},
					items: tc.items}, unusable: tc.unusable}
			}})
			runs := &recordingRuns{startFound: 40, startEmitted: 38, startRejected: tc.startRejected, progressErr: tc.progressErr}
			rec := &recordingReconciler{}
			uo := &recordingUnobserved{err: tc.recordErr}
			deps := CrawlRequestDeps{
				Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry: reg, RunRepo: runs, Reconciler: rec, Kinds: kinds,
			}
			if !tc.noRecorder {
				deps.Unobserved = uo
			}
			h := NewCrawlRequestHandler(deps)
			body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
			}))
			require.NoError(t, err)
			raw := json.RawMessage(body)
			require.NoError(t, h.Execute(ctx, &raw))

			if tc.wantFail {
				require.Zero(t, runs.completes, "the slice is not completed")
				require.Empty(t, rec.calls)
				if tc.wantRecorded != nil {
					require.Equal(t, [][]jobqueue.UnobservedListing{tc.wantRecorded}, uo.calls)
				}
				return
			}
			require.Equal(t, 1, runs.completes)
			require.Equal(t, tc.wantTruncated, runs.truncated)
			if tc.wantReconcile {
				require.Len(t, rec.calls, 1)
			} else {
				require.Empty(t, rec.calls)
			}
			if tc.wantRecorded != nil {
				require.Equal(t, [][]jobqueue.UnobservedListing{tc.wantRecorded}, uo.calls)
				require.Equal(t, []string{"run-1"}, uo.runs)
			}
		})
	}
}
