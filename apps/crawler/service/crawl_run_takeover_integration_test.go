//go:build integration

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v2"
	"github.com/pitabwire/frame/v2/frametests"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// resumeRecorder is a resumable connector that records every checkpoint it is
// asked to resume from, then serves one final page.
type resumeRecorder struct {
	mu      sync.Mutex
	resumed []connectors.CheckpointState
}

func (c *resumeRecorder) Type() domain.SourceType { return domain.SourceSchemaOrg }
func (c *resumeRecorder) Crawl(context.Context, domain.Source) connectors.CrawlIterator {
	return &exhaustibleIterator{pagedIterator{pages: 1}}
}
func (c *resumeRecorder) CrawlResume(_ context.Context, _ domain.Source, cp *connectors.CheckpointState) connectors.CrawlIterator {
	c.mu.Lock()
	c.resumed = append(c.resumed, *cp)
	c.mu.Unlock()
	return &exhaustibleIterator{pagedIterator{pages: 1}}
}

// F27: the pod that owns a crawl run is killed mid-run (its lease lapses).
// The watchdog sweep re-drives the run; the continuation reaches two live
// crawler pods at once. Exactly one resumes the run, from its persisted
// cursor, and completes it.
func TestCrawlRun_OwnerKilledMidRun_AnotherPodResumesExactlyOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&domain.CrawlRun{}))
	require.NoError(t, g.Exec(`CREATE UNIQUE INDEX idx_crawl_runs_active ON crawl_runs (source_id) WHERE status IN ('running','paused')`).Error)
	runs := repository.NewCrawlRunRepository(func(context.Context, bool) *gorm.DB { return g })

	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithName("crawl-takeover-test"), frametests.WithNoopDriver())
	defer svc.Stop(ctx)
	continuations := &envCollector[eventsv1.CrawlRequestV1]{topic: eventsv1.TopicCrawlRequests}
	svc.EventsManager().Add(continuations)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCrawlRequests, 2*time.Second)

	const leaseTTLSec = 300
	src := &domain.Source{Type: domain.SourceSchemaOrg, Status: domain.SourceActive, BaseURL: "https://jobs.example.test", Kinds: []string{"job"}}
	src.ID = "src-1"

	// Pod A starts the run and gets to page 4 before it is killed.
	run, started, err := runs.StartRun(ctx, src.ID, time.Now().UTC(), "crawler-pod-a", leaseTTLSec*time.Second)
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, runs.Progress(ctx, run.ID, "crawler-pod-a", json.RawMessage(`{"page":4}`), 4, "https://jobs.example.test/p4", leaseTTLSec*time.Second))
	// Killed: nothing renews the lease, which lapses.
	require.NoError(t, g.Exec(`UPDATE crawl_runs SET lease_expires_at = now() - interval '1 minute' WHERE id = ?`, run.ID).Error)

	// The watchdog cron fires.
	rec := httptest.NewRecorder()
	CrawlRunWatchdogHandler(svc, runs, nil, 50, 5, leaseTTLSec)(rec,
		httptest.NewRequest(http.MethodPost, "/admin/crawl/runs/sweep", nil).WithContext(ctx))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Eventually(t, func() bool { return continuations.Len() == 1 }, 5*time.Second, 10*time.Millisecond)
	cont := continuations.Snapshot()[0]
	require.Equal(t, run.ID, cont.Payload.RunID)

	// A second sweep right away must not re-drive the run again.
	rec = httptest.NewRecorder()
	CrawlRunWatchdogHandler(svc, runs, nil, 50, 5, leaseTTLSec)(rec,
		httptest.NewRequest(http.MethodPost, "/admin/crawl/runs/sweep", nil).WithContext(ctx))
	require.Equal(t, http.StatusOK, rec.Code)
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, 1, continuations.Len(), "a reclaimed run is debounced")

	// The continuation is delivered to two live pods concurrently.
	conn := &resumeRecorder{}
	reg := connectors.NewRegistry()
	reg.Register(conn)
	body, err := json.Marshal(cont)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for _, owner := range []string{"crawler-pod-b", "crawler-pod-c"} {
		h := NewCrawlRequestHandler(CrawlRequestDeps{
			Svc:            svc,
			Sources:        &fakeSourceGetter{rows: map[string]*domain.Source{src.ID: src}},
			Registry:       reg,
			RunRepo:        runs,
			Owner:          owner,
			RunLeaseTTLSec: leaseTTLSec,
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw := json.RawMessage(append([]byte(nil), body...))
			assert.NoError(t, h.Execute(ctx, &raw))
		}()
	}
	wg.Wait()

	conn.mu.Lock()
	resumed := append([]connectors.CheckpointState(nil), conn.resumed...)
	conn.mu.Unlock()
	require.Len(t, resumed, 1, "exactly one pod resumes the run")
	require.JSONEq(t, `{"page":4}`, string(resumed[0].Cursor), "resumed from the persisted cursor")
	require.Equal(t, 4, resumed[0].PageIdx)

	got, err := runs.GetByID(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, domain.CrawlRunCompleted, got.Status, "the resumed run completes")
	require.Equal(t, 1, got.Attempt, "the lost owner counted once toward the stuck backstop")

	// The killed pod comes back and tries to persist its stale progress.
	require.ErrorIs(t, runs.Progress(ctx, run.ID, "crawler-pod-a", json.RawMessage(`{"page":5}`), 5, "", leaseTTLSec*time.Second),
		repository.ErrRunLeaseLost)
}
