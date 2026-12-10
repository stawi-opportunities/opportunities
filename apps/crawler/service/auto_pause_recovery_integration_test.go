//go:build integration

package service

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// recoveryFixture is one paused (or not) source and the history that
// explains its state.
type recoveryFixture struct {
	name     string
	src      domain.Source
	jobs     []domain.CrawlJob // newest last
	run      bool              // a crawl run was opened
	operator *domain.SourceStatus
	// wantCause is the cause it is resumed for; "" means it stays as it is.
	wantCause string
}

const dnsFailure = `workday list https://x.wd3.myworkdayjobs.com/wday/cxs/x/jobs: all 5 attempts failed: do request: Post "https://x.wd3.myworkdayjobs.com/wday/cxs/x/jobs": dial tcp: lookup x.wd3.myworkdayjobs.com on 10.43.0.10:53: server misbehaving`

func failedJob(code, msg string) domain.CrawlJob {
	return domain.CrawlJob{Status: domain.CrawlFailed, ErrorCode: code, ErrorMessage: msg}
}

func autoPaused(t domain.SourceType, baseURL string, failures int) domain.Source {
	return domain.Source{Type: t, BaseURL: baseURL, Status: domain.SourcePaused, ConsecutiveFailures: failures,
		CrawlIntervalSec: 43200, Kinds: []string{"job"}}
}

func TestAutoPauseRecovery_ResumesOnlyCrawlerPausesWithAGoneCause(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	sources := repository.NewSourceRepository(db)
	crawls := repository.NewCrawlRepository(db)
	audit := adminaudit.NewRepository(db)

	paused, active := domain.SourcePaused, domain.SourceActive
	policySeed := seeds.SeedKey{Type: domain.SourceGenericHTML, BaseURL: "https://review.example.test"}

	fixtures := []recoveryFixture{
		{name: "robots unreachable", wantCause: CauseRobotsUnreachable,
			src:  autoPaused(domain.SourceSitemap, "https://jobs.robots-a.test", 5),
			jobs: []domain.CrawlJob{failedJob("robots_unreachable", "jobs.robots-a.test: robots.txt unreachable")}},
		{name: "robots unreachable, then rate-limited slices", wantCause: CauseRobotsUnreachable,
			src: autoPaused(domain.SourceWorkday, "https://a.wd3.myworkdayjobs.com/Careers", 5),
			jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable"),
				failedJob(CodeRateLimited, "429")}},
		{name: "second source of a host already listed", wantCause: CauseRobotsUnreachable,
			src:  autoPaused(domain.SourceGenericHTML, "https://jobs.robots-a.test/category/drivers/", 5),
			jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")}},
		{name: "engine not registered, registered now", wantCause: CauseConnectorNotRegistered,
			src: autoPaused(domain.SourcePDFAdverts, "https://www.hospital.example.test/careers/", 1)},
		{name: "cluster DNS resolver failure", wantCause: CauseDNSResolverFailure,
			src:  autoPaused(domain.SourceWorkday, "https://x.wd3.myworkdayjobs.com/Careers", 5),
			jobs: []domain.CrawlJob{failedJob("iterator_failed", dnsFailure)}},

		{name: "engine still not registered",
			src: autoPaused(domain.SourceOracleORC, "https://unregistered.example.test", 1)},
		{name: "never crawled, failure count but crawl history",
			src:  autoPaused(domain.SourceSitemap, "https://history.example.test", 1),
			jobs: []domain.CrawlJob{{Status: domain.CrawlSucceeded}}},
		{name: "failure count, crawl run opened",
			src: autoPaused(domain.SourceSitemap, "https://run.example.test", 1), run: true},
		{name: "never crawled, recipe engine (recipe_required)",
			src: autoPaused(domain.SourceGenericHTML, "https://recipe.example.test", 1)},
		{name: "never crawled, no failure (paused by hand on the crawler)",
			src: autoPaused(domain.SourceSitemap, "https://quiet.example.test", 0)},
		{name: "paused for a source fault",
			src:  autoPaused(domain.SourceAPI, "https://api.forbidden.example.test", 5),
			jobs: []domain.CrawlJob{failedJob("iterator_failed", "api page https://api.forbidden.example.test returned status 403")}},
		{name: "robots error long ago, source fault last",
			src: autoPaused(domain.SourceWorkday, "https://b.wd1.myworkdayjobs.com/External", 5),
			jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable"),
				failedJob("iterator_failed", "status 404")}},
		{name: "robots unreachable but fewer than five failures (not the breaker)",
			src:  autoPaused(domain.SourceSitemap, "https://few.example.test", 2),
			jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")}},
		{name: "operator paused it",
			src:      autoPaused(domain.SourceSitemap, "https://operator.example.test", 5),
			jobs:     []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")},
			operator: &paused},
		{name: "opted out", src: autoPaused(domain.SourceSitemap, "https://careers.optedout.example.test", 5),
			jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")}},
		{name: "seeded paused for review", src: autoPaused(policySeed.Type, policySeed.BaseURL, 1)},
		{name: "operator stopped", src: func() domain.Source {
			s := autoPaused(domain.SourceSitemap, "https://stopped.example.test", 5)
			s.LastStoppedBy = "operator-1"
			return s
		}(), jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")}},
		{name: "discovery waiting for review", src: func() domain.Source {
			s := autoPaused(domain.SourceSitemap, "https://discovered.example.test", 1)
			s.DiscoveryReview = domain.DiscoveryReviewPending
			return s
		}()},
		{name: "active source", src: func() domain.Source {
			s := autoPaused(domain.SourceSitemap, "https://active.example.test", 0)
			s.Status = domain.SourceActive
			return s
		}()},
	}
	// A seed retirement paused this one; a later failure update cleared the
	// seed-retire marker, the seed_retirements record stays.
	fixtures = append(fixtures, recoveryFixture{name: "seed retirement, marker cleared",
		src:  autoPaused(domain.SourceSitemap, "https://retired.example.test", 5),
		jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")}})
	// Only an intent row (a planned change) says paused: not an operator pause.
	fixtures = append(fixtures, recoveryFixture{name: "operator intent row only", wantCause: CauseRobotsUnreachable,
		src:  autoPaused(domain.SourceSitemap, "https://intent.example.test", 5),
		jobs: []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")}})
	// An operator resumed this one before; the crawler paused it again later
	// (robots): the latest operator change left it active, so it recovers.
	fixtures = append(fixtures, recoveryFixture{name: "operator resumed earlier, crawler paused later",
		wantCause: CauseRobotsUnreachable,
		src:       autoPaused(domain.SourceSitemap, "https://resumed-earlier.example.test", 5),
		jobs:      []domain.CrawlJob{failedJob("robots_unreachable", "robots.txt unreachable")},
		operator:  &active})

	base := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	ids := map[string]string{}
	for i := range fixtures {
		f := &fixtures[i]
		f.src.NextCrawlAt = base
		require.NoError(t, sources.Create(ctx, &f.src), f.name)
		ids[f.name] = f.src.ID
		for j, job := range f.jobs {
			job.SourceID = f.src.ID
			job.ScheduledAt = base
			job.CreatedAt = base.Add(time.Duration(j) * time.Minute)
			job.IdempotencyKey = f.src.ID + ":" + job.CreatedAt.Format(time.RFC3339)
			require.NoError(t, crawls.Create(ctx, &job), f.name)
		}
		if f.run {
			require.NoError(t, g.Create(&domain.CrawlRun{SourceID: f.src.ID, Status: domain.CrawlRunCompleted}).Error)
		}
		if f.operator != nil {
			after := f.src
			after.Status = *f.operator
			require.NoError(t, audit.Record(ctx, adminaudit.Change{ActorID: "operator-1", Action: "source.update",
				ResourceType: "source", ResourceID: f.src.ID, After: adminaudit.SourceSnapshot(&after)}))
		}
	}
	require.NoError(t, g.Create(&repository.SeedRetirement{RetirementID: "test-2026-12", SourceType: string(domain.SourceSitemap),
		BaseURL: "https://retired.example.test", Paused: true, AppliedAt: base}).Error)
	intentAfter := domain.Source{Type: domain.SourceSitemap, BaseURL: "https://intent.example.test", Status: domain.SourcePaused}
	require.NoError(t, audit.Record(ctx, adminaudit.Change{ActorID: "operator-1", Action: "source.crawl_limits",
		ResourceType: "source", ResourceID: ids["operator intent row only"], After: adminaudit.SourceSnapshot(&intentAfter),
		Phase: adminaudit.PhaseIntent}))
	optEntry, err := optout.NewEntry("domain", "optedout.example.test", "the site asked", base, "owner")
	require.NoError(t, err)
	require.NoError(t, optout.NewRepository(db).Create(ctx, optEntry))

	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	recovery := &AutoPauseRecovery{
		DB:          db,
		PausedSeeds: map[seeds.SeedKey]string{policySeed: "policy/formerly-excluded-2026-12.json"},
		EngineRegistered: func(t domain.SourceType) bool {
			return t != domain.SourceOracleORC
		},
		Spacing: 3 * time.Minute,
		Now:     func() time.Time { return now },
	}

	rep, err := recovery.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]int{
		CauseRobotsUnreachable:      5,
		CauseConnectorNotRegistered: 1,
		CauseDNSResolverFailure:     1,
	}, rep.Resumed)
	require.Equal(t, map[string]int{
		SkipOtherCause:     8,
		SkipOperatorPaused: 1,
		SkipOptedOut:       1,
		SkipSeededPaused:   1,
		SkipSeedRetired:    1,
	}, rep.Skipped)
	require.Equal(t, 19, rep.Candidates, "stopped, discovery-pending and active sources are not candidates")

	var nextCrawls []time.Time
	hostSlot := map[string][]time.Time{}
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			got, err := sources.GetByID(ctx, ids[f.name])
			require.NoError(t, err)
			entries, err := audit.List(ctx, adminaudit.Filter{ActorID: AutoPauseRecoveryActor, ResourceID: got.ID})
			require.NoError(t, err)
			if f.wantCause == "" {
				require.Equal(t, f.src.Status, got.Status, "left as it was")
				require.Equal(t, f.src.ConsecutiveFailures, got.ConsecutiveFailures)
				require.True(t, got.NextCrawlAt.Equal(base), "next crawl untouched")
				require.Empty(t, entries, "no audit row for a source left alone")
				return
			}
			require.Equal(t, domain.SourceActive, got.Status)
			require.Zero(t, got.ConsecutiveFailures, "failure count reset like an operator resume")
			require.Empty(t, got.WaitingState)
			require.False(t, got.NextCrawlAt.Before(now), "next crawl staggered from now")
			nextCrawls = append(nextCrawls, got.NextCrawlAt)
			host := sourceHost(got.BaseURL)
			hostSlot[host] = append(hostSlot[host], got.NextCrawlAt)

			require.Len(t, entries, 1)
			e := entries[0]
			require.Equal(t, "source.resume", e.Action)
			require.Equal(t, "source", e.ResourceType)
			require.Contains(t, e.Reason, f.wantCause)
			var before, after adminaudit.SourceView
			require.NoError(t, json.Unmarshal(e.Before, &before))
			require.NoError(t, json.Unmarshal(e.After, &after))
			require.Equal(t, domain.SourcePaused, before.Status)
			require.Equal(t, domain.SourceActive, after.Status)
		})
	}

	// Staggered: every resumed source is due at its own slot, Spacing apart,
	// and two sources of one host are not next to each other.
	sort.Slice(nextCrawls, func(i, j int) bool { return nextCrawls[i].Before(nextCrawls[j]) })
	require.Len(t, nextCrawls, 7)
	for i := 1; i < len(nextCrawls); i++ {
		require.Equal(t, recovery.Spacing, nextCrawls[i].Sub(nextCrawls[i-1]))
	}
	shared := hostSlot["jobs.robots-a.test"]
	require.Len(t, shared, 2)
	gap := shared[1].Sub(shared[0])
	if gap < 0 {
		gap = -gap
	}
	require.Greater(t, gap, recovery.Spacing, "same-host sources are spread apart")

	t.Run("a second run does nothing", func(t *testing.T) {
		again, err := recovery.Run(ctx)
		require.NoError(t, err)
		require.Zero(t, again.Total())
	})

	t.Run("a recovered source paused again is not resumed twice", func(t *testing.T) {
		id := ids["robots unreachable"]
		require.NoError(t, recordBreakerFailure(ctx, sources, id, 0, repository.AutoPauseFailures))
		row, err := sources.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, domain.SourcePaused, row.Status, "the breaker paused it again")

		again, err := recovery.Run(ctx)
		require.NoError(t, err)
		require.Zero(t, again.Total())
		require.Equal(t, 1, again.Skipped[SkipAlreadyRecovered])
		row, err = sources.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, domain.SourcePaused, row.Status)
	})
}

// The resume is a compare-and-set on the row as read: a source changed
// since it was listed (an operator acted) is left alone.
func TestResumeAutoPaused_LeavesARowChangedSinceItWasRead(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	sources := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })

	src := autoPaused(domain.SourceSitemap, "https://cas.example.test", 5)
	require.NoError(t, sources.Create(ctx, &src))
	listed, err := sources.GetByID(ctx, src.ID)
	require.NoError(t, err)
	time.Sleep(5 * time.Millisecond)
	require.NoError(t, sources.FlagNeedsTuning(ctx, src.ID, true)) // a change after the read
	next := time.Now().UTC().Add(time.Hour)

	ok, err := sources.ResumeAutoPaused(ctx, src.ID, listed.UpdatedAt, next)
	require.NoError(t, err)
	require.False(t, ok, "stale read: not resumed")
	row, err := sources.GetByID(ctx, src.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SourcePaused, row.Status)

	ok, err = sources.ResumeAutoPaused(ctx, src.ID, row.UpdatedAt, next)
	require.NoError(t, err)
	require.True(t, ok, "fresh read: resumed")
	row, err = sources.GetByID(ctx, src.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SourceActive, row.Status)
	require.Zero(t, row.ConsecutiveFailures)
}

// The setup Job reads the paused seeds from the seed tree: every board of
// the policy review file is held, whatever else is paused for review.
func TestPausedSeeds_HoldsThePolicyReviewBoards(t *testing.T) {
	held, err := seeds.PausedSeeds("../../../seeds")
	require.NoError(t, err)
	policy := 0
	for _, file := range held {
		if strings.HasPrefix(file, "policy/") {
			policy++
		}
	}
	require.Equal(t, 44, policy)
	require.Greater(t, len(held), policy, "other seeds paused for review are held too")
}

// recordBreakerFailure records a failure outside any run, pausing at the
// breaker's threshold as the page-completed handler does when the
// mass-failure valve is not open.
func recordBreakerFailure(ctx context.Context, sources *repository.SourceRepository, id string, health float64, consecutive int) error {
	_, err := sources.RecordFailure(ctx, id, "", health, consecutive, consecutive >= repository.AutoPauseFailures)
	return err
}
