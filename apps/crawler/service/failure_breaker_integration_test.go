//go:build integration

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// breakerDB is a migrated crawl database with the page-completed handler on
// the real source repository.
type breakerDB struct {
	ctx     context.Context
	g       *gorm.DB
	sources *repository.SourceRepository
	h       *PageCompletedHandler
	n       int
}

func newBreakerDB(t *testing.T) *breakerDB {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	sources := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	return &breakerDB{ctx: ctx, g: g, sources: sources, h: NewPageCompletedHandler(sources)}
}

func (d *breakerDB) source(t *testing.T, name string) string {
	t.Helper()
	src := &domain.Source{Type: domain.SourceSitemap, BaseURL: "https://" + name + ".example.test",
		Status: domain.SourceActive, HealthScore: 1, CrawlIntervalSec: 43200, Kinds: []string{"job"}}
	require.NoError(t, d.sources.Create(d.ctx, src))
	return src.ID
}

// complete delivers one crawl.page.completed event, as a fresh delivery.
func (d *breakerDB) complete(t *testing.T, ev eventsv1.CrawlPageCompletedV1) {
	t.Helper()
	d.n++
	env := eventsv1.NewEnvelope(eventsv1.TopicCrawlPageCompleted, ev)
	env.EventID = fmt.Sprintf("evt-%d", d.n)
	body, err := json.Marshal(env)
	require.NoError(t, err)
	raw := json.RawMessage(body)
	require.NoError(t, d.h.Execute(d.ctx, &raw))
}

func (d *breakerDB) get(t *testing.T, id string) *domain.Source {
	t.Helper()
	src, err := d.sources.GetByID(d.ctx, id)
	require.NoError(t, err)
	return src
}

func failed(sourceID, runID, msg string) eventsv1.CrawlPageCompletedV1 {
	return eventsv1.CrawlPageCompletedV1{SourceID: sourceID, RunID: runID, ErrorCode: CodeIteratorFailed, ErrorMessage: msg}
}

// The watchdog re-drives a failing run up to its stuck ceiling and every
// slice reports the failure. jobwebkenya reached the breaker on five of them,
// all from one run. A run's failure counts once.
func TestFailureBreaker_ReDrivesOfOneRunCountOnce(t *testing.T) {
	d := newBreakerDB(t)
	id := d.source(t, "jobwebkenya")

	for range 8 {
		d.complete(t, failed(id, "run-a", "list: status 503"))
	}
	src := d.get(t, id)
	require.Equal(t, 1, src.ConsecutiveFailures, "eight re-drives of one run are one failure")
	require.Equal(t, domain.SourceActive, src.Status)
	require.InDelta(t, 0.8, src.HealthScore, 1e-6, "health decays once per run")

	d.complete(t, failed(id, "run-b", "list: status 503"))
	require.Equal(t, 2, d.get(t, id).ConsecutiveFailures, "the next run counts")

	// A success ends the streak; a later slice of the same run that fails
	// again counts once more (the run's earlier failure was forgiven).
	d.complete(t, eventsv1.CrawlPageCompletedV1{SourceID: id, RunID: "run-b", JobsFound: 3, JobsEmitted: 3})
	require.Zero(t, d.get(t, id).ConsecutiveFailures)
	d.complete(t, failed(id, "run-b", "list: status 503"))
	d.complete(t, failed(id, "run-b", "list: status 503"))
	require.Equal(t, 1, d.get(t, id).ConsecutiveFailures)
}

// After a power cut the node's resolver answers SERVFAIL for about 80
// minutes. The crawler reports those slices as infra_unavailable: however
// many runs see it, no source loses health, counts a failure or is paused.
func TestFailureBreaker_DNSOutagePausesNothing(t *testing.T) {
	d := newBreakerDB(t)
	var ids []string
	for i := range 12 {
		ids = append(ids, d.source(t, fmt.Sprintf("board-%d", i)))
	}
	for _, id := range ids {
		for r := range 10 {
			d.complete(t, eventsv1.CrawlPageCompletedV1{SourceID: id, RunID: fmt.Sprintf("run-%d", r),
				ErrorCode:    CodeInfraUnavailable,
				ErrorMessage: "dial tcp: lookup board.example.test on 10.43.0.10:53: server misbehaving"})
		}
	}
	for _, id := range ids {
		src := d.get(t, id)
		require.Equal(t, domain.SourceActive, src.Status)
		require.Zero(t, src.ConsecutiveFailures)
		require.InDelta(t, 1.0, src.HealthScore, 1e-6)
	}
}

// A genuine source fault keeps counting: five runs that each end in a 404
// pause the source.
func TestFailureBreaker_GenuineFaultStreakStillPauses(t *testing.T) {
	d := newBreakerDB(t)
	id := d.source(t, "gone")
	for r := range repository.AutoPauseFailures {
		d.complete(t, failed(id, fmt.Sprintf("run-%d", r), "list: status 404 Not Found"))
		d.complete(t, failed(id, fmt.Sprintf("run-%d", r), "list: status 404 Not Found")) // a re-drive
	}
	src := d.get(t, id)
	require.Equal(t, repository.AutoPauseFailures, src.ConsecutiveFailures)
	require.Equal(t, domain.SourcePaused, src.Status)
}

// When a large share of the sources crawled recently are failing, the
// problem is most likely ours (an outage the classifier does not know): the
// breaker counts the failure but pauses nobody.
func TestFailureBreaker_MassFailureValve(t *testing.T) {
	cases := []struct {
		name       string
		failing    int // other sources failing in the window
		healthy    int // other sources crawled fine in the window
		stale      int // other sources failing, but outside the window
		wantStatus domain.SourceStatus
	}{
		{name: "most sources failing: nobody paused", failing: 6, healthy: 5, wantStatus: domain.SourceDegraded},
		{name: "few sources failing: the breaker pauses", failing: 1, healthy: 12, wantStatus: domain.SourcePaused},
		{name: "old failures are outside the window", failing: 1, healthy: 12, stale: 20, wantStatus: domain.SourcePaused},
		{name: "too few sources crawled to tell: the breaker pauses", failing: 3, healthy: 1, wantStatus: domain.SourcePaused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newBreakerDB(t)
			d.h.MassFailurePercent = 30
			d.h.MassFailureWindow = time.Hour
			d.h.MassFailureMinSources = 10
			for i := range tc.failing {
				id := d.source(t, fmt.Sprintf("failing-%d", i))
				d.complete(t, failed(id, "run-x", "dial tcp 203.0.113.5:443: i/o timeout"))
			}
			for i := range tc.healthy {
				id := d.source(t, fmt.Sprintf("healthy-%d", i))
				d.complete(t, eventsv1.CrawlPageCompletedV1{SourceID: id, RunID: "run-y", JobsFound: 2, JobsEmitted: 2})
			}
			for i := range tc.stale {
				id := d.source(t, fmt.Sprintf("stale-%d", i))
				d.complete(t, failed(id, "run-z", "dial tcp 203.0.113.5:443: i/o timeout"))
				require.NoError(t, d.g.Model(&domain.Source{}).Where("id = ?", id).
					Update("last_outcome_at", time.Now().UTC().Add(-3*time.Hour)).Error)
			}

			id := d.source(t, "at-the-line")
			require.NoError(t, d.g.Model(&domain.Source{}).Where("id = ?", id).
				Update("consecutive_failures", repository.AutoPauseFailures-1).Error)
			d.complete(t, failed(id, "run-last", "dial tcp 203.0.113.5:443: i/o timeout"))

			src := d.get(t, id)
			require.Equal(t, repository.AutoPauseFailures, src.ConsecutiveFailures, "the failure is still counted")
			require.Equal(t, tc.wantStatus, src.Status)
		})
	}
}
