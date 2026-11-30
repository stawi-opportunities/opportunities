//go:build integration

package seeds_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The African coverage seeds land with their stock recipe active, the
// declared country and status: the MyJobMag sitemap sources, the
// Greenhouse feed and the ReliefWeb API sources are active (ReliefWeb
// answers once it approves the appname; until then the crawler treats its
// 403 as pending authorisation).
func TestSeedLoad_AfricanSourcesGetTheirRecipes(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	sources := repository.NewSourceRepository(db)
	recipes := repository.NewRecipeRepository(db)
	require.NoError(t, stock.LoadDir("../../definitions/stock-recipes"))

	_, err = seeds.LoadAndInsertWithRecipes(ctx, "../../seeds", sources, nil, recipes)
	require.NoError(t, err)

	cases := []struct {
		typ     domain.SourceType
		baseURL string
		country string
		status  domain.SourceStatus
		list    string
	}{
		{domain.SourceSitemap, "https://www.myjobmag.co.ke", "KE", domain.SourceActive, "sitemap"},
		{domain.SourceSitemap, "https://www.myjobmag.com", "NG", domain.SourceActive, "sitemap"},
		{domain.SourceSitemap, "https://www.myjobmag.co.za", "ZA", domain.SourceActive, "sitemap"},
		{domain.SourceAPI, "https://boards-api.greenhouse.io", "", domain.SourceActive, "api"},
		{domain.SourceAPI, "https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=KEN", "KE", domain.SourceActive, "api"},
		{domain.SourceAPI, "https://api.reliefweb.int/v2/jobs?filter[field]=country.iso3&filter[value]=UGA", "UG", domain.SourceActive, "api"},
	}
	for _, tc := range cases {
		t.Run(tc.baseURL, func(t *testing.T) {
			row, err := sources.GetByTypeAndURL(ctx, tc.typ, tc.baseURL)
			require.NoError(t, err)
			require.NotNil(t, row)
			require.Equal(t, tc.country, row.Country)
			require.Equal(t, tc.status, row.Status)
			rec, err := recipes.Active(ctx, row.ID)
			require.NoError(t, err)
			require.NotNil(t, rec, "stock recipe must be active on the seeded source")
			require.Equal(t, tc.list, rec.List.Mode)
		})
	}

	// The existing MyJobMag listing-page source (generic_html) is a
	// different row: the sitemap seed must not replace or merge it.
	old, err := sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://www.myjobmag.co.ke")
	require.NoError(t, err)
	require.NotNil(t, old)
	oldRec, err := recipes.Active(ctx, old.ID)
	require.NoError(t, err)
	require.NotNil(t, oldRec)
	require.Equal(t, "selector", oldRec.List.Mode)
}
