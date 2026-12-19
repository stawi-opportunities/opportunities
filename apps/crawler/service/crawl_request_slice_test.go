package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
	"github.com/stawi-opportunities/opportunities/pkg/opening"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// pagedIterator serves `pages` empty pages. It cannot tell whether a page was
// the last one; exhaustibleIterator can (connectors.ExhaustibleIterator).
type pagedIterator struct {
	pages, served int
	share         int // the worldwide share the last page was read with
}

func (it *pagedIterator) Next(ctx context.Context) bool {
	it.share = opening.Share(ctx)
	if it.served >= it.pages {
		return false
	}
	it.served++
	return true
}
func (it *pagedIterator) Items() []domain.ExternalOpportunity { return nil }
func (it *pagedIterator) RawPayload() []byte                  { return nil }
func (it *pagedIterator) HTTPStatus() int                     { return 200 }
func (it *pagedIterator) Err() error                          { return nil }
func (it *pagedIterator) Cursor() json.RawMessage             { return nil }
func (it *pagedIterator) Content() *content.Extracted         { return nil }
func (it *pagedIterator) Checkpoint() *connectors.CheckpointState {
	return &connectors.CheckpointState{Cursor: json.RawMessage(`{"page":0}`), PageIdx: it.served}
}

type exhaustibleIterator struct{ pagedIterator }

func (it *exhaustibleIterator) Exhausted() bool { return it.served >= it.pages }

type fakeConnector struct {
	typ  domain.SourceType
	iter func() connectors.CrawlIterator
}

func (c fakeConnector) Type() domain.SourceType { return c.typ }
func (c fakeConnector) Crawl(context.Context, domain.Source) connectors.CrawlIterator {
	return c.iter()
}

// recordingRuns is a CrawlRunStore that records how each slice ended.
type recordingRuns struct {
	mu        sync.Mutex
	yields    int
	completes int
	fails     int
	filtered  int
	// progressErr is returned by Progress (e.g. repository.ErrRunLeaseLost).
	progressErr error
	// startAttempt is the attempt count of the run StartRun returns.
	startAttempt int
	startedAt    time.Time
	// startFound / startEmitted are the totals of the run's earlier slices.
	startFound, startEmitted int
	// startRejected is the rejected total of the run's earlier slices.
	startRejected int
	// truncated is the truncation the last Complete recorded.
	truncated string
	// lastYieldFailed / lastYieldLease: the last Yield's failed flag and lease.
	lastYieldFailed bool
	lastYieldLease  time.Duration
	// rateLimitedYields counts YieldRateLimited calls; startedAgo backdates
	// the run StartRun returns.
	rateLimitedYields int
	startedAgo        time.Duration
	progressAgo       time.Duration
	failCode          string
	// startCursor is the run's persisted cursor when the slice claims it.
	startCursor json.RawMessage
}

func (r *recordingRuns) StartRun(_ context.Context, sourceID string, _ time.Time, _ string, _ time.Duration) (*domain.CrawlRun, bool, error) {
	r.startedAt = time.Now().UTC().Add(-r.startedAgo)
	run := &domain.CrawlRun{SourceID: sourceID, StartedAt: r.startedAt, LastProgressAt: time.Now().UTC().Add(-r.progressAgo), Attempt: r.startAttempt,
		JobsFound: r.startFound, JobsEmitted: r.startEmitted, JobsRejected: r.startRejected, Cursor: r.startCursor}
	run.ID = "run-1"
	return run, true, nil
}
func (r *recordingRuns) Claim(context.Context, string, string, time.Duration) (*domain.CrawlRun, bool, error) {
	return nil, false, nil
}
func (r *recordingRuns) Progress(context.Context, string, string, json.RawMessage, int, string, time.Duration) error {
	return r.progressErr
}
func (r *recordingRuns) Yield(_ context.Context, _, _ string, failed bool, _ json.RawMessage, _ int, _ string, lease time.Duration, _, _, _ int) error {
	r.mu.Lock()
	r.yields++
	r.lastYieldFailed, r.lastYieldLease = failed, lease
	r.mu.Unlock()
	return nil
}
func (r *recordingRuns) YieldRateLimited(_ context.Context, _, _ string, _ json.RawMessage, _ int, _ string, lease time.Duration, _, _, _ int) error {
	r.mu.Lock()
	r.rateLimitedYields++
	r.lastYieldLease = lease
	r.mu.Unlock()
	return nil
}
func (r *recordingRuns) MarkFiltered(context.Context, string, string) error {
	r.mu.Lock()
	r.filtered++
	r.mu.Unlock()
	return nil
}
func (r *recordingRuns) Complete(_ context.Context, _, _ string, _ json.RawMessage, _ int, _ string, _, _, _ int, truncated string) error {
	r.mu.Lock()
	r.completes++
	r.truncated = truncated
	r.mu.Unlock()
	return nil
}
func (r *recordingRuns) Fail(_ context.Context, _, _, code, _ string, _, _, _ int) error {
	r.mu.Lock()
	r.fails++
	r.failCode = code
	r.mu.Unlock()
	return nil
}

// F23: a slice whose budget runs out on the source's last page must complete
// the run. Yielding re-enqueued a continuation that resumed at the final page
// (pagination none: page 0) and fetched it again until the stuck ceiling.
func TestCrawlRequest_SliceBudgetOnLastPageCompletesTheRun(t *testing.T) {
	cases := []struct {
		name           string
		iter           func() connectors.CrawlIterator
		maxPages       int
		wantYield      int
		wantComplete   int
		wantContinuing int
	}{
		{
			name:         "single page, budget spent on it: complete",
			iter:         func() connectors.CrawlIterator { return &exhaustibleIterator{pagedIterator{pages: 1}} },
			maxPages:     1,
			wantComplete: 1,
		},
		{
			// No IngestQueue wired reads as a backlogged ingest queue.
			name:         "ingest backlogged after the last page: complete",
			iter:         func() connectors.CrawlIterator { return &exhaustibleIterator{pagedIterator{pages: 1}} },
			maxPages:     50,
			wantComplete: 1,
		},
		{
			name:           "ingest backlogged with pages left: yield and continue",
			iter:           func() connectors.CrawlIterator { return &exhaustibleIterator{pagedIterator{pages: 3}} },
			maxPages:       50,
			wantYield:      1,
			wantContinuing: 1,
		},
		{
			name:           "budget spent with pages left: yield and continue",
			iter:           func() connectors.CrawlIterator { return &exhaustibleIterator{pagedIterator{pages: 3}} },
			maxPages:       1,
			wantYield:      1,
			wantContinuing: 1,
		},
		{
			name:           "iterator that cannot tell: yield and continue (unchanged)",
			iter:           func() connectors.CrawlIterator { return &pagedIterator{pages: 1} },
			maxPages:       1,
			wantYield:      1,
			wantContinuing: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-slice-test"), frametests.WithNoopDriver())
			defer svc.Stop(ctx)
			continuations := &envCollector[eventsv1.CrawlRequestV1]{topic: eventsv1.TopicCrawlRequests}
			svc.EventsManager().Add(continuations)
			go func() { _ = svc.Run(ctx, "") }()
			frametest.WaitPublisherReady(t, svc, eventsv1.TopicCrawlRequests, 5*time.Second)

			src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
			src.ID = "src-1"
			reg := connectors.NewRegistry()
			reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: tc.iter})
			runs := &recordingRuns{}
			h := NewCrawlRequestHandler(CrawlRequestDeps{
				Svc:           svc,
				Sources:       &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry:      reg,
				RunRepo:       runs,
				SliceMaxPages: tc.maxPages,
			})

			body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
			}))
			require.NoError(t, err)
			raw := json.RawMessage(body)
			require.NoError(t, h.Execute(ctx, &raw))

			require.Equal(t, tc.wantComplete, runs.completes, "Complete calls")
			require.Equal(t, tc.wantYield, runs.yields, "Yield calls")
			require.Zero(t, runs.fails)
			if tc.wantContinuing > 0 {
				require.Eventually(t, func() bool { return continuations.Len() == tc.wantContinuing },
					5*time.Second, 10*time.Millisecond, "continuation emitted")
			} else {
				time.Sleep(100 * time.Millisecond)
				require.Zero(t, continuations.Len(), "a finished run must not enqueue a continuation")
			}
		})
	}
}

// F27: a slice that lost its run's lease (it outlived the lease and another
// pod took the run over) stops at once and writes nothing more: no Yield, no
// Complete, no continuation, so it cannot clobber the new owner's cursor.
func TestCrawlRequest_LostLeaseAbandonsTheSlice(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-lease-lost-test"), frametests.WithNoopDriver())
	defer svc.Stop(ctx)
	continuations := &envCollector[eventsv1.CrawlRequestV1]{topic: eventsv1.TopicCrawlRequests}
	svc.EventsManager().Add(continuations)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCrawlRequests, 5*time.Second)

	src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
	src.ID = "src-1"
	served := &exhaustibleIterator{pagedIterator{pages: 5}}
	reg := connectors.NewRegistry()
	reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator { return served }})
	runs := &recordingRuns{progressErr: repository.ErrRunLeaseLost}
	h := NewCrawlRequestHandler(CrawlRequestDeps{
		Svc:              svc,
		Sources:          &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
		Registry:         reg,
		RunRepo:          runs,
		SliceMaxPages:    50,
		WorldwideShareFn: StaticInt(25),
	})
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
		RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
	}))
	require.NoError(t, err)
	raw := json.RawMessage(body)
	require.NoError(t, h.Execute(ctx, &raw))

	require.Equal(t, 1, served.served, "the slice stops at the first page whose progress was refused")
	require.Zero(t, runs.yields)
	require.Zero(t, runs.completes)
	require.Zero(t, runs.fails)
	time.Sleep(100 * time.Millisecond)
	require.Zero(t, continuations.Len())
	require.Equal(t, 25, served.share, "the crawl reads the worldwide share setting")
}

// erroringIterator serves `pages` pages, then fails.
type erroringIterator struct{ pagedIterator }

func (it *erroringIterator) Err() error {
	if it.served >= it.pages {
		return errors.New("upstream 503")
	}
	return nil
}

// The stuck ceiling counts consecutive slices without progress. A slice that
// persisted pages (Progress resets attempt in the store) and then hit one
// transient error must be yielded for a retry, not failed as stuck on the
// attempt count read when the slice claimed the run.
func TestCrawlRequest_ErrorAfterProgressIsNotStuck(t *testing.T) {
	cases := []struct {
		name      string
		pages     int
		wantYield int
		wantFail  int
	}{
		{name: "a page persisted, then an error: yield for retry", pages: 1, wantYield: 1},
		{name: "error before any page: the ceiling is reached", pages: 0, wantFail: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-stuck-test"), frametests.WithNoopDriver())
			defer svc.Stop(ctx)

			src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
			src.ID = "src-1"
			reg := connectors.NewRegistry()
			reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
				return &erroringIterator{pagedIterator{pages: tc.pages}}
			}})
			runs := &recordingRuns{startAttempt: 4}
			h := NewCrawlRequestHandler(CrawlRequestDeps{
				Svc:                 svc,
				Sources:             &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
				Registry:            reg,
				RunRepo:             runs,
				SliceMaxPages:       50,
				RunStuckMaxAttempts: 5,
			})
			body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
				RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
			}))
			require.NoError(t, err)
			raw := json.RawMessage(body)
			require.NoError(t, h.Execute(ctx, &raw))

			require.Equal(t, tc.wantYield, runs.yields, "Yield calls")
			require.Equal(t, tc.wantFail, runs.fails, "Fail calls")
		})
	}
}

// The slice lease token is stored in crawl_runs.owner (varchar(64)): it must
// fit whatever process owner is configured, and stay unique per slice.
func TestSliceLeaseToken_FitsTheOwnerColumn(t *testing.T) {
	for _, owner := range []string{"crawler-" + strings.Repeat("x", 20), strings.Repeat("p", 200), ""} {
		a, b := sliceLeaseToken(owner), sliceLeaseToken(owner)
		require.LessOrEqual(t, len(a), domain.CrawlRunOwnerMaxLen, owner)
		require.NotEqual(t, a, b, "unique per slice")
	}
	require.True(t, strings.HasPrefix(sliceLeaseToken("crawler-abc"), "crawler-abc:"))
}

// stuckIterator serves one page whose checkpoint never moves, then fails.
type stuckIterator struct{ erroringIterator }

func (it *stuckIterator) Checkpoint() *connectors.CheckpointState {
	return &connectors.CheckpointState{Cursor: json.RawMessage(`{"page":0}`), PageIdx: 0}
}

// H2: a slice whose pages did not move the cursor made no progress, so an
// error at the ceiling fails the run instead of yielding it forever.
func TestCrawlRequest_UnchangedCursorIsNotProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-noprogress-test"), frametests.WithNoopDriver())
	defer svc.Stop(ctx)

	src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
	src.ID = "src-1"
	reg := connectors.NewRegistry()
	reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
		return &stuckIterator{erroringIterator{pagedIterator{pages: 1}}}
	}})
	runs := &recordingRuns{startAttempt: 4, startCursor: json.RawMessage(`{"page":0}`)}
	h := NewCrawlRequestHandler(CrawlRequestDeps{
		Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
		Registry: reg, RunRepo: runs, SliceMaxPages: 50, RunStuckMaxAttempts: 5,
	})
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
		RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
	}))
	require.NoError(t, err)
	raw := json.RawMessage(body)
	require.NoError(t, h.Execute(ctx, &raw))
	require.Equal(t, 1, runs.fails, "no cursor movement: the ceiling is reached")
	require.Zero(t, runs.yields)
}

type filteredIterator struct{ exhaustibleIterator }

func (it *filteredIterator) Filtered() bool { return true }

// A run whose iterator skipped unchanged entries is marked filtered before
// it completes (crawl_runs.filtered, read by the MaxAge exemption).
func TestCrawlRequest_FilteredRunIsMarked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-filtered-test"), frametests.WithNoopDriver())
	defer svc.Stop(ctx)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCrawlRequests, 5*time.Second)

	src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
	src.ID = "src-1"
	reg := connectors.NewRegistry()
	reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
		return &filteredIterator{exhaustibleIterator{pagedIterator{pages: 1}}}
	}})
	runs := &recordingRuns{}
	h := NewCrawlRequestHandler(CrawlRequestDeps{
		Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
		Registry: reg, RunRepo: runs, SliceMaxPages: 50,
	})
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
		RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
	}))
	require.NoError(t, err)
	raw := json.RawMessage(body)
	require.NoError(t, h.Execute(ctx, &raw))
	require.Equal(t, 1, runs.completes)
	require.Equal(t, 1, runs.filtered)
}

// rateLimitedIterator serves one page, then the host answers 429.
type rateLimitedIterator struct{ pagedIterator }

func (it *rateLimitedIterator) Err() error {
	if it.served >= it.pages {
		return fmt.Errorf("workday list: %w", crawlpolicy.ErrRateLimited)
	}
	return nil
}

// A host answering 429 (after the client's retries) asks the crawler to slow
// down: the run is released for a jittered back-off without touching its
// attempt count or last progress (YieldRateLimited), and never failed, even
// at its last attempt. A run with no progress for more than a day (a host
// answering only 429) fails as rate_limited, so it does not stay "running"
// for ever; a long run that is still progressing keeps backing off.
func TestCrawlRequest_RateLimitedBacksOff(t *testing.T) {
	run := func(t *testing.T, startedAgo, progressAgo time.Duration) *recordingRuns {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-ratelimit-test"), frametests.WithNoopDriver())
		defer svc.Stop(ctx)

		src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
		src.ID = "src-1"
		reg := connectors.NewRegistry()
		reg.Register(fakeConnector{typ: domain.SourceSchemaOrg, iter: func() connectors.CrawlIterator {
			return &rateLimitedIterator{pagedIterator{pages: 0}}
		}})
		runs := &recordingRuns{startAttempt: 4, startedAgo: startedAgo, progressAgo: progressAgo}
		h := NewCrawlRequestHandler(CrawlRequestDeps{
			Svc: svc, Sources: &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
			Registry: reg, RunRepo: runs, SliceMaxPages: 50, RunStuckMaxAttempts: 5,
		})
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCrawlRequests, eventsv1.CrawlRequestV1{
			RequestID: "req-1", SourceID: src.ID, ScheduledAt: time.Now().UTC(),
		}))
		require.NoError(t, err)
		raw := json.RawMessage(body)
		require.NoError(t, h.Execute(ctx, &raw))
		return runs
	}
	t.Run("backs off", func(t *testing.T) {
		runs := run(t, time.Hour, time.Hour)
		require.Zero(t, runs.fails, "never failed, even at the last attempt")
		require.Zero(t, runs.completes)
		require.Zero(t, runs.yields, "not an ordinary yield (that resets attempt and progress)")
		require.Equal(t, 1, runs.rateLimitedYields)
		require.GreaterOrEqual(t, runs.lastYieldLease, rateLimitBase)
		require.Less(t, runs.lastYieldLease, 2*rateLimitBase)
	})
	t.Run("no progress for more than a day: failed", func(t *testing.T) {
		runs := run(t, 3*rateLimitMaxRunAge, rateLimitMaxRunAge+time.Hour)
		require.Equal(t, 1, runs.fails)
		require.Equal(t, CodeRateLimited, runs.failCode)
		require.Zero(t, runs.rateLimitedYields)
	})
	t.Run("a long run still progressing backs off", func(t *testing.T) {
		runs := run(t, 3*rateLimitMaxRunAge, time.Hour)
		require.Zero(t, runs.fails, "a slow board is not failed on its first 429 after a day")
		require.Equal(t, 1, runs.rateLimitedYields)
	})
}
