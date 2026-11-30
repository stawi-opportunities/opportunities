//go:build integration

package seeds_test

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

// The setup Job pauses the MyJobMag listing-page rows the sitemap sources
// replace, once: a second run changes nothing, a row an operator
// re-activates stays active, and an operator's own stop is not touched.
func TestApplyRetirements_PausesReplacedSeedsOnce(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	sources := repository.NewSourceRepository(db)
	retirements := repository.NewSeedRetirementRepository(db)

	_, err = seeds.LoadAndInsert(ctx, "../../seeds", sources, nil)
	require.NoError(t, err)
	list, err := seeds.Retirements()
	require.NoError(t, err)

	za, err := sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://www.myjobmag.co.za")
	require.NoError(t, err)
	require.NotNil(t, za)
	require.NoError(t, sources.DisableSource(ctx, za.ID)) // an operator stop

	n, err := seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Equal(t, 2, n, "KE and NG paused; the disabled ZA row left alone")

	for url, want := range map[string]domain.SourceStatus{
		"https://www.myjobmag.co.ke":    domain.SourcePaused,
		"https://www.myjobmag.com":      domain.SourcePaused,
		"https://www.myjobmag.co.za":    domain.SourceDisabled,
		"https://www.myjobmagghana.com": domain.SourceActive, // no sitemap replacement
	} {
		row, err := sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, url)
		require.NoError(t, err)
		require.Equal(t, want, row.Status, url)
	}
	sitemap, err := sources.GetByTypeAndURL(ctx, domain.SourceSitemap, "https://www.myjobmag.co.ke")
	require.NoError(t, err)
	require.Equal(t, domain.SourceActive, sitemap.Status, "the replacement keeps crawling")

	n, err = seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Zero(t, n, "idempotent")

	ke, err := sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://www.myjobmag.co.ke")
	require.NoError(t, err)
	require.NoError(t, sources.EnableSource(ctx, ke.ID)) // operator brings it back
	n, err = seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Zero(t, n)
	ke, err = sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://www.myjobmag.co.ke")
	require.NoError(t, err)
	require.Equal(t, domain.SourceActive, ke.Status, "a re-activated row is not paused again")

	// An operator Stop then Start of a retired row sticks too: the
	// retirement is recorded per source, not inferred from its status.
	ng, err := sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://www.myjobmag.com")
	require.NoError(t, err)
	require.NoError(t, sources.StopSource(ctx, ng.ID, "operator@example.org", time.Now()))
	require.NoError(t, sources.StartSource(ctx, ng.ID))
	n, err = seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Zero(t, n)
	ng, err = sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://www.myjobmag.com")
	require.NoError(t, err)
	require.Equal(t, domain.SourceActive, ng.Status, "stop then start by an operator sticks")

	var recorded int64
	require.NoError(t, g.Model(&repository.SeedRetirement{}).Count(&recorded).Error)
	require.EqualValues(t, 3, recorded, "one record per retired source, including the one left alone")
}
