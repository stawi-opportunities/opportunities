package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v2"
	"github.com/pitabwire/frame/v2/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
)

type reconcileCall struct {
	sourceID string
	cutoff   time.Time
}

type recordingReconciler struct {
	mu    sync.Mutex
	calls []reconcileCall
}

func (r *recordingReconciler) RequestSourceReconcile(_ context.Context, sourceID string, crawlStartedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, reconcileCall{sourceID, crawlStartedAt})
	return nil
}

// acceptAllFrontier is a frontier that takes every URL.
type acceptAllFrontier struct{ frontier.Frontier }

func (acceptAllFrontier) Enqueue(_ context.Context, urls []frontier.URL) ([]frontier.EnqueueResult, error) {
	out := make([]frontier.EnqueueResult, len(urls))
	for i := range out {
		out[i].Inserted = true
	}
	return out, nil
}

// F26: a run that reaches the end of the board requests the source's
// reconciliation with the run's start as the cutoff. The crawler only records
// the request (crawl DB); the worker applies it on the product DB. A frontier
// source only discovered URLs (their listings are fetched later, and URLs
// already in the frontier are not re-fetched), so it must not be reconciled.
func TestCrawlRequest_CompletedRunRequestsReconcile(t *testing.T) {
	cases := []struct {
		name     string
		frontier bool
		want     int
	}{
		{name: "direct extraction: reconcile", want: 1},
		{name: "frontier discovery: no reconcile", frontier: true, want: 0},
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
			reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
				return &exhaustibleIterator{pagedIterator{pages: 1}}
			}})
			runs := &recordingRuns{}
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
			require.Len(t, rec.calls, tc.want)
			if tc.want > 0 {
				require.Equal(t, src.ID, rec.calls[0].sourceID)
				require.Equal(t, runs.startedAt, rec.calls[0].cutoff, "cutoff is the run's start")
			}
		})
	}
}
