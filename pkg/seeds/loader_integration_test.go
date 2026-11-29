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

// The crawler loads the seeds at every boot, so the second load updates
// every existing row. Both loads run through a Frame pool, as in production.
func TestLoadAndUpsert_RepoSeedsLoadTwice(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, sqlDB)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })

	first, err := seeds.LoadAndUpsert(ctx, "../../seeds", repo, nil)
	require.NoError(t, err)
	require.Positive(t, first)

	second, err := seeds.LoadAndUpsert(ctx, "../../seeds", repo, nil)
	require.NoError(t, err, "reloading seeds over existing rows")
	require.Equal(t, first, second)

	var rows int64
	require.NoError(t, g.Model(&domain.Source{}).Count(&rows).Error)
	require.Positive(t, rows)
}
