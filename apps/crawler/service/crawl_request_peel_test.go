package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pitabwire/frame/v2"
	"github.com/pitabwire/frame/v2/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// countingPeeler records how many inline peel calls the crawl made.
type countingPeeler struct {
	calls atomic.Int32
	err   error
}

func (p *countingPeeler) PeelHowToApply(_ context.Context, _, _, desc string) (string, string, error) {
	p.calls.Add(1)
	if p.err != nil {
		return "", "", p.err
	}
	return "Public details only", "Email apply@example.test", nil
}

// listingIterator serves one page holding the given listings.
type listingIterator struct {
	pagedIterator
	items []domain.ExternalOpportunity
}

func (it *listingIterator) Items() []domain.ExternalOpportunity { return it.items }
func (it *listingIterator) Exhausted() bool                     { return it.served >= it.pages }

func peelTestListing() domain.ExternalOpportunity {
	return domain.ExternalOpportunity{
		Kind:        "job",
		Title:       "Backend Engineer",
		Description: strings.Repeat("Build and run the platform services. ", 6) + "To apply, email apply@example.test.",
		ApplyURL:    "https://jobs.example.test/1",
	}
}

func runPeelCrawl(t *testing.T, deps CrawlRequestDeps, items []domain.ExternalOpportunity) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-peel-test"), frametests.WithNoopDriver())
	defer svc.Stop(ctx)

	src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
	src.ID = "src-peel"
	reg := connectors.NewRegistry()
	reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
		return &listingIterator{pagedIterator: pagedIterator{pages: 1}, items: items}
	}})
	deps.Svc = svc
	deps.Sources = &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}}
	deps.Registry = reg
	h := NewCrawlRequestHandler(deps)

	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
		RequestID: "req-peel", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
	}))
	require.NoError(t, err)
	raw := json.RawMessage(body)
	return h.Execute(ctx, &raw)
}

// HOW_TO_APPLY_INLINE=false (the default): the crawl makes no inference call
// per accepted listing, even with a peeler wired; the backfill peels later.
func TestCrawlRequest_InlinePeelOffMakesNoInferenceCalls(t *testing.T) {
	peeler := &countingPeeler{}
	_ = runPeelCrawl(t, CrawlRequestDeps{HowToApply: peeler}, []domain.ExternalOpportunity{peelTestListing(), peelTestListing()})
	require.Zero(t, peeler.calls.Load(), "no inline peel when HowToApplyInline is false")
}

func TestCrawlRequest_InlinePeelOnPeelsAcceptedListings(t *testing.T) {
	peeler := &countingPeeler{}
	// No IngestQueue is wired, so the slice stops after the first listing's
	// enqueue attempt; the peel runs before it.
	_ = runPeelCrawl(t, CrawlRequestDeps{HowToApply: peeler, HowToApplyInline: true}, []domain.ExternalOpportunity{peelTestListing()})
	require.Equal(t, int32(1), peeler.calls.Load())
}

// A peel failure must not fail or retry the crawl message: the error is
// logged and the slice carries on exactly as with peeling disabled.
func TestCrawlRequest_InlinePeelErrorDoesNotChangeTheOutcome(t *testing.T) {
	off := runPeelCrawl(t, CrawlRequestDeps{}, []domain.ExternalOpportunity{peelTestListing()})
	failing := &countingPeeler{err: errors.New("inference timeout")}
	on := runPeelCrawl(t, CrawlRequestDeps{HowToApply: failing, HowToApplyInline: true}, []domain.ExternalOpportunity{peelTestListing()})
	require.Equal(t, int32(1), failing.calls.Load())
	require.Equal(t, off == nil, on == nil, "peel error changed the handler result: off=%v on=%v", off, on)
}
