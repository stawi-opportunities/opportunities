//go:build integration

package seeds_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func seedDB(t *testing.T, ctx context.Context) (func(context.Context, bool) *gorm.DB, *sql.DB) {
	t.Helper()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	return func(context.Context, bool) *gorm.DB { return g }, sqlDB
}

// A source still running the stock recipe a setup Job installed follows
// that recipe's new versions (new Greenhouse tenants, Himalayas' cursor
// paging); a recipe an operator or the generator replaced is left alone.
func TestSeedLoad_RefreshesUnmodifiedStockRecipes(t *testing.T) {
	ctx := context.Background()
	db, _ := seedDB(t, ctx)
	sources := repository.NewSourceRepository(db)
	recipes := repository.NewRecipeRepository(db)
	require.NoError(t, stock.LoadDir("../../definitions/stock-recipes"))
	_, err := seeds.LoadAndInsertWithRecipes(ctx, "../../seeds", sources, nil, recipes)
	require.NoError(t, err)

	gh, err := sources.GetByTypeAndURL(ctx, domain.SourceAPI, "https://boards-api.greenhouse.io")
	require.NoError(t, err)
	hi, err := sources.GetByTypeAndURL(ctx, domain.SourceAPI, "https://himalayas.app")
	require.NoError(t, err)

	// An older stock version on Greenhouse (as a previous release left it);
	// an operator's own recipe on Himalayas.
	old := *stock.Get("greenhouse-africa")
	old.List.Tenants = []string{"moniepoint", "branch"}
	old.List.LocationFilter = ""
	require.NoError(t, recipes.Activate(ctx, gh.ID, &old, 1.0, "stock:greenhouse-africa", nil))
	mine := *stock.Get("himalayas")
	mine.List.Pagination.MaxPages = 3
	require.NoError(t, recipes.Activate(ctx, hi.ID, &mine, 1.0, "admin:operator@example.org", nil))

	_, err = seeds.LoadAndInsertWithRecipes(ctx, "../../seeds", sources, nil, recipes)
	require.NoError(t, err)

	got, err := recipes.Active(ctx, gh.ID)
	require.NoError(t, err)
	require.Contains(t, got.List.Tenants, "givedirectly", "the stock recipe's new tenants")
	require.NotContains(t, got.List.Tenants, "oafkenya", "a board dropped from the stock recipe leaves the refreshed one")
	require.Equal(t, "africa", got.List.LocationFilter)
	got, err = recipes.Active(ctx, hi.ID)
	require.NoError(t, err)
	require.Equal(t, 3, got.List.Pagination.MaxPages, "an operator's recipe is not replaced")

	// A second run with nothing new changes nothing.
	hist, err := recipes.History(ctx, gh.ID)
	require.NoError(t, err)
	_, err = seeds.LoadAndInsertWithRecipes(ctx, "../../seeds", sources, nil, recipes)
	require.NoError(t, err)
	again, err := recipes.History(ctx, gh.ID)
	require.NoError(t, err)
	require.Len(t, again, len(hist))
}

// An engine-type retirement pauses every source of the engine once
// (SmartRecruiters' API robots.txt admits only LinkedInBot).
func TestApplyRetirements_EngineType(t *testing.T) {
	ctx := context.Background()
	db, _ := seedDB(t, ctx)
	sources := repository.NewSourceRepository(db)
	for _, u := range []string{"https://api.smartrecruiters.com/v1/companies/StandardBank1", "https://api.smartrecruiters.com/v1/companies/Yassir"} {
		inserted, err := sources.InsertIfAbsent(ctx, &domain.Source{Type: domain.SourceSmartRecruitersAPI, BaseURL: u,
			Status: domain.SourceActive, Kinds: pq.StringArray{"job"}})
		require.NoError(t, err)
		require.True(t, inserted)
	}
	list, err := seeds.Retirements()
	require.NoError(t, err)
	retirements := repository.NewSeedRetirementRepository(db)
	n, err := seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	for _, u := range []string{"https://api.smartrecruiters.com/v1/companies/StandardBank1", "https://api.smartrecruiters.com/v1/companies/Yassir"} {
		row, err := sources.GetByTypeAndURL(ctx, domain.SourceSmartRecruitersAPI, u)
		require.NoError(t, err)
		require.Equal(t, domain.SourcePaused, row.Status, u)
	}
	n, err = seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Zero(t, n, "once")
}

// One Acre Fund's terms forbid republishing its content: a standalone row an
// earlier release minted for one of its Greenhouse boards is paused once with
// the retirement's marker (so its listings drain by MaxAge), while the
// shared Greenhouse aggregate keeps crawling its other employers and its
// stock recipe no longer lists the boards.
func TestApplyRetirements_OneAcreFundTerms(t *testing.T) {
	ctx := context.Background()
	db, _ := seedDB(t, ctx)
	sources := repository.NewSourceRepository(db)
	recipes := repository.NewRecipeRepository(db)
	require.NoError(t, stock.LoadDir("../../definitions/stock-recipes"))
	_, err := seeds.LoadAndInsertWithRecipes(ctx, "../../seeds", sources, nil, recipes)
	require.NoError(t, err)

	const legacy = "https://boards.greenhouse.io/oafkenya"
	inserted, err := sources.InsertIfAbsent(ctx, &domain.Source{Type: domain.SourceGenericHTML, BaseURL: legacy,
		Status: domain.SourceActive, Kinds: pq.StringArray{"job"}})
	require.NoError(t, err)
	require.True(t, inserted)

	all, err := seeds.Retirements()
	require.NoError(t, err)
	var list []seeds.Retirement
	for _, r := range all {
		if r.ID == "oneacrefund-terms-2026-11" {
			list = append(list, r)
		}
	}
	require.Len(t, list, 1)
	require.True(t, list[0].Dropped)
	retirements := repository.NewSeedRetirementRepository(db)
	n, err := seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Equal(t, 1, n, "only the legacy One Acre Fund row exists to pause")

	row, err := sources.GetByTypeAndURL(ctx, domain.SourceGenericHTML, legacy)
	require.NoError(t, err)
	require.Equal(t, domain.SourcePaused, row.Status)
	require.Equal(t, "seed-retire:oneacrefund-terms-2026-11", row.LastStoppedBy)

	gh, err := sources.GetByTypeAndURL(ctx, domain.SourceAPI, "https://boards-api.greenhouse.io")
	require.NoError(t, err)
	require.Equal(t, domain.SourceActive, gh.Status, "the aggregate keeps crawling")
	active, err := recipes.Active(ctx, gh.ID)
	require.NoError(t, err)
	require.NotContains(t, active.List.Tenants, "oneacrefund")
	require.NotContains(t, active.List.Tenants, "oafkenya")
	require.Contains(t, active.List.Tenants, "givedirectly")

	n, err = seeds.ApplyRetirements(ctx, retirements, list)
	require.NoError(t, err)
	require.Zero(t, n, "once")
}
