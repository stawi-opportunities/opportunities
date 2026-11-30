package service

import (
	"context"
	"encoding/json"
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

// A pass that ended complete but whose listings the accept gate refused (a
// challenge page gives a listing with empty fields) did not observe those
// postings: it must not reconcile them away, whether the refusal was in an
// earlier slice of the run or in this one.
func TestCrawlRequest_RejectedListingsBlockReconcile(t *testing.T) {
	kinds, err := opportunity.LoadFromDir("../../../definitions/opportunity-kinds")
	require.NoError(t, err)
	cases := []struct {
		name          string
		items         []domain.ExternalOpportunity
		startRejected int
	}{
		{name: "rejected in an earlier slice", startRejected: 1},
		{name: "rejected in this slice", items: []domain.ExternalOpportunity{{Kind: "job", ApplyURL: "https://jobs.example.test/1"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-reject-test"), frametests.WithNoopDriver())
			defer svc.Stop(ctx)

			src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test",
				Kinds: []string{"job"}}
			src.ID = "src-1"
			reg := connectors.NewRegistry()
			reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
				return &itemIterator{reportingIterator: reportingIterator{exhaustibleIterator: exhaustibleIterator{pagedIterator{pages: 1}}, complete: true}, items: tc.items}
			}})
			runs := &recordingRuns{startFound: 40, startEmitted: 38, startRejected: tc.startRejected}
			rec := &recordingReconciler{}
			h := NewCrawlRequestHandler(CrawlRequestDeps{
				Svc:        svc,
				Sources:    &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry:   reg,
				RunRepo:    runs,
				Reconciler: rec,
				Kinds:      kinds,
			})
			body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
			}))
			require.NoError(t, err)
			raw := json.RawMessage(body)
			require.NoError(t, h.Execute(ctx, &raw))

			require.Equal(t, 1, runs.completes)
			require.Equal(t, TruncatedItemsRejected, runs.truncated)
			require.Empty(t, rec.calls, "no reconcile after a pass with refused listings")
		})
	}
}
