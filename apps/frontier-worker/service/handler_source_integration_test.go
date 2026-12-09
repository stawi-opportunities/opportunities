//go:build integration

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/frontier"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type fakeFrontier struct {
	mu        sync.Mutex
	completed []string
	failed    []string
	deferred  map[string]time.Time
}

func (f *fakeFrontier) Enqueue(context.Context, []frontier.URL) ([]frontier.EnqueueResult, error) {
	return nil, nil
}
func (f *fakeFrontier) Dequeue(context.Context, int, string) ([]frontier.URL, error) { return nil, nil }
func (f *fakeFrontier) Complete(_ context.Context, c frontier.Claim) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completed = append(f.completed, c.URLID)
	return nil
}
func (f *fakeFrontier) Defer(_ context.Context, c frontier.Claim, until time.Time, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deferred == nil {
		f.deferred = map[string]time.Time{}
	}
	f.deferred[c.URLID] = until
	return false, nil
}
func (f *fakeFrontier) Fail(_ context.Context, c frontier.Claim, _ error, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, c.URLID)
	return nil
}

type countingDoer struct {
	mu   sync.Mutex
	hits int
	body string
}

func (d *countingDoer) Do(*http.Request) (*http.Response, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hits++
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(d.body))}, nil
}

// A paused source's frontier URLs are deferred without a fetch, and a URL on
// the opt-out list is deferred instead of retried: neither is lost.
// robots.txt disallowing it would not matter.
func TestRunOne_SkipsPausedSourcesAndClosedURLs(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	sources := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	for id, st := range map[string]domain.SourceStatus{"paused": domain.SourcePaused, "active": domain.SourceActive} {
		require.NoError(t, g.Create(&domain.Source{BaseModel: domain.BaseModel{ID: id}, Type: domain.SourceGenericHTML,
			BaseURL: "https://" + id + ".example.org", Status: st, Kinds: pq.StringArray{"job"}}).Error)
	}

	doer := &countingDoer{body: "User-agent: *\nDisallow: /closed/\n"}
	fr := &fakeFrontier{}
	optOuts := crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
		{Kind: crawlpolicy.OptOutURLPrefix, Value: "https://active.example.org/closed"},
	}))
	h := NewHandler(Deps{Frontier: fr, Sources: sources, MaxAttempts: 3,
		Fetcher: httpx.NewClientFromDoer(doer, "opportunities-bot/2.0").HonourCrawlDelay().WithOptOuts(optOuts)})

	h.runOne(ctx, frontier.URL{URLID: "u1", SourceID: "paused", CanonicalURL: "https://paused.example.org/job/1"})
	require.Zero(t, doer.hits, "a paused source's URL is not fetched")
	require.Contains(t, fr.deferred, "u1")
	require.Empty(t, fr.completed, "deferred, not completed")

	h.runOne(ctx, frontier.URL{URLID: "u2", SourceID: "active", CanonicalURL: "https://active.example.org/closed/1"})
	require.Zero(t, doer.hits, "nothing is fetched from an opted-out URL, robots.txt included")
	require.Contains(t, fr.deferred, "u2")
	require.Empty(t, fr.completed)
	require.Empty(t, fr.failed, "an opted-out URL spends no attempt")

	// An unreadable list defers too: nothing fetched, no attempt spent.
	h = NewHandler(Deps{Frontier: fr, Sources: sources, MaxAttempts: 3,
		Fetcher: httpx.NewClientFromDoer(doer, "opportunities-bot/2.0").WithOptOuts(brokenOptOuts{})})
	h.runOne(ctx, frontier.URL{URLID: "u3", SourceID: "active", CanonicalURL: "https://active.example.org/job/3"})
	require.Zero(t, doer.hits)
	require.Contains(t, fr.deferred, "u3")
	require.Empty(t, fr.failed, "an unreadable opt-out list spends no attempt")
}

type brokenOptOuts struct{}

func (brokenOptOuts) OptOutList(context.Context) (crawlpolicy.OptOutList, error) {
	return crawlpolicy.OptOutList{}, errors.New("db down")
}
