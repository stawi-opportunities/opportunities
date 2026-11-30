//go:build integration

package seeds_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/seeds"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The Oracle Recruiting Cloud seed loads into the greenfield schema as an
// active oracle_orc source with no recipe, and a second load changes
// nothing (seeds are insert-only).
func TestSeedLoad_OracleORCSource(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	sources := repository.NewSourceRepository(db)
	recipes := repository.NewRecipeRepository(db)

	_, err = seeds.LoadAndInsertWithRecipes(ctx, "../../seeds", sources, nil, recipes)
	require.NoError(t, err)

	const base = "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_2019"
	row, err := sources.GetByTypeAndURL(ctx, domain.SourceOracleORC, base)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, domain.SourceActive, row.Status)
	require.Equal(t, "Norwegian Refugee Council (NRC)", row.Name)
	require.False(t, row.FrontierEnabled, "the engine reads the API itself; the frontier would fetch the career-site page")
	rec, err := recipes.Active(ctx, row.ID)
	require.NoError(t, err)
	require.Nil(t, rec, "an engine source needs no recipe")

	rep, err := seeds.LoadAndInsertWithRecipes(ctx, "../../seeds", sources, nil, recipes)
	require.NoError(t, err)
	require.Zero(t, rep.Inserted)
}
