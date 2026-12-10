//go:build integration

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The first per-country ReliefWeb retirement found sources already paused by
// the failure breaker: it recorded them without pausing them (seed_retirements
// paused=false), so the one-time auto-pause recovery took them for breaker
// pauses and resumed them, and they crawl again, failing with 403. The second
// retirement pauses the ones crawling now, and the recovery never resumes a
// board a dropped retirement gave up, however it came to be paused.
func TestReliefWebPerCountry_RetiredForGoodAndNeverRecovered(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	sources := repository.NewSourceRepository(db)
	crawls := repository.NewCrawlRepository(db)
	retirements := repository.NewSeedRetirementRepository(db)

	const (
		ken = "https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=KEN"
		nga = "https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=NGA"
	)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	// KEN: resumed by the recovery, crawling and failing again. NGA: paused
	// by the breaker again since, on a resolver failure.
	kenSrc := domain.Source{Type: domain.SourceAPI, BaseURL: ken, Status: domain.SourceActive, ConsecutiveFailures: 2,
		CrawlIntervalSec: 43200, Kinds: []string{"job"}, NextCrawlAt: base}
	ngaSrc := autoPaused(domain.SourceAPI, nga, repository.AutoPauseFailures)
	ngaSrc.NextCrawlAt = base
	for _, s := range []*domain.Source{&kenSrc, &ngaSrc} {
		require.NoError(t, sources.Create(ctx, s))
		job := failedJob(CodeIteratorFailed, dnsFailure)
		job.SourceID, job.ScheduledAt, job.CreatedAt = s.ID, base, base
		job.IdempotencyKey = s.ID + ":" + base.Format(time.RFC3339)
		require.NoError(t, crawls.Create(ctx, &job))
		// The first retirement saw it paused and recorded it unpaused.
		require.NoError(t, g.Create(&repository.SeedRetirement{RetirementID: "reliefweb-per-country-2026-12",
			SourceType: string(domain.SourceAPI), BaseURL: s.BaseURL, Paused: false, AppliedAt: base}).Error)
	}

	list, err := seeds.Retirements()
	require.NoError(t, err)
	n, err := seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the crawling KEN source is paused; NGA is paused already")

	kenRow, err := sources.GetByID(ctx, kenSrc.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SourcePaused, kenRow.Status)
	require.Equal(t, "seed-retire:reliefweb-per-country-2026-12-b", kenRow.LastStoppedBy)

	// A later failure update clears the retirement's marker: the recovery
	// must still leave both alone.
	require.NoError(t, g.Model(&domain.Source{}).Where("id = ?", kenSrc.ID).
		Updates(map[string]any{"last_stopped_by": "", "consecutive_failures": repository.AutoPauseFailures}).Error)

	dropped, err := seeds.DroppedBoards()
	require.NoError(t, err)
	recovery := &AutoPauseRecovery{DB: db, Dropped: dropped, Spacing: time.Minute,
		EngineRegistered: func(domain.SourceType) bool { return true }}
	rep, err := recovery.Run(ctx)
	require.NoError(t, err)
	require.Zero(t, rep.Total(), "no per-country ReliefWeb source is resumed")
	require.Equal(t, 2, rep.Skipped[SkipSeedRetired])
	for _, id := range []string{kenSrc.ID, ngaSrc.ID} {
		row, err := sources.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, domain.SourcePaused, row.Status)
	}
}
