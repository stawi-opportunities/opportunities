package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
)

// failingIterator serves no page and fails with err.
type failingIterator struct {
	pagedIterator
	err error
}

func (it *failingIterator) Err() error { return it.err }

// runFailingSlice drives one slice of a run whose iterator fails with err and
// returns how the run ended and the page-completed event it emitted.
func runFailingSlice(t *testing.T, err error, startedAgo, progressAgo time.Duration) (*recordingRuns, eventsv1.CrawlPageCompletedV1) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-infra-test"), frametests.WithNoopDriver())
	defer svc.Stop(ctx)
	col := &envCollector[eventsv1.CrawlPageCompletedV1]{topic: eventsv1.TopicCrawlPageCompleted}
	svc.EventsManager().Add(col)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCrawlPageCompleted, 5*time.Second)

	src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
	src.ID = "src-1"
	reg := connectors.NewRegistry()
	reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
		return &failingIterator{err: err}
	}})
	runs := &recordingRuns{startAttempt: 4, startedAgo: startedAgo, progressAgo: progressAgo}
	h := NewCrawlRequestHandler(CrawlRequestDeps{
		Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
		Registry: reg, RunRepo: runs, SliceMaxPages: 50, RunStuckMaxAttempts: 5,
	})
	body, mErr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
		RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
	}))
	require.NoError(t, mErr)
	raw := json.RawMessage(body)
	require.NoError(t, h.Execute(ctx, &raw))
	require.Eventually(t, func() bool { return col.Len() == 1 }, 5*time.Second, 20*time.Millisecond)
	return runs, col.Snapshot()[0].Payload
}

// A slice that fails on the crawler's own network (the cluster resolver
// answering SERVFAIL after a power cut) backs off like a 429: the run is
// released without a failed attempt and the event says infra_unavailable, so
// the source is not blamed. Only a run that has seen nothing but that for
// more than a day fails, as an ordinary (counted) failure: a site whose DNS
// is broken for good is still paused in the end.
func TestCrawlRequest_InfraFailureBacksOffWithoutBlamingTheSource(t *testing.T) {
	servfail := fmt.Errorf("sitemap fetch: %w", &net.DNSError{Err: "server misbehaving", Name: "jobs.example.test", Server: "10.43.0.10:53", IsTemporary: true})

	t.Run("backs off", func(t *testing.T) {
		runs, ev := runFailingSlice(t, servfail, time.Hour, time.Hour)
		require.Zero(t, runs.fails, "not failed, even at the last attempt")
		require.Zero(t, runs.yields, "not a failed attempt")
		require.Equal(t, 1, runs.rateLimitedYields)
		require.Equal(t, CodeInfraUnavailable, ev.ErrorCode)
		require.Equal(t, "run-1", ev.RunID)
	})
	t.Run("nothing but infra failures for more than a day: counted failure", func(t *testing.T) {
		runs, ev := runFailingSlice(t, servfail, 3*rateLimitMaxRunAge, rateLimitMaxRunAge+time.Hour)
		require.Equal(t, 1, runs.fails)
		require.Equal(t, CodeIteratorFailed, runs.failCode)
		require.Equal(t, CodeIteratorFailed, ev.ErrorCode)
	})
	t.Run("a source fault is an ordinary failed attempt", func(t *testing.T) {
		runs, ev := runFailingSlice(t, fmt.Errorf("list: status 404 Not Found"), time.Hour, time.Hour)
		require.Zero(t, runs.rateLimitedYields)
		require.Equal(t, 1, runs.fails, "fourth attempt of five: the run fails")
		require.Equal(t, CodeIteratorFailed, ev.ErrorCode)
		require.Equal(t, "run-1", ev.RunID, "the event names the run so its re-drives count once")
	})
}
