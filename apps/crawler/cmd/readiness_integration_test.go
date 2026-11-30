//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestDBReadiness(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T) *gorm.DB {
		g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, g.AutoMigrate(&domain.Source{}))
		return g
	}
	g := open(t)
	dbFn := func(context.Context, bool) *gorm.DB { return g }

	t.Run("no sources is ready", func(t *testing.T) {
		var n int64
		require.NoError(t, g.Model(&domain.Source{}).Count(&n).Error)
		require.Zero(t, n)
		require.NoError(t, newDBReadiness(ctx, dbFn).CheckHealth())
	})

	t.Run("only paused sources is ready", func(t *testing.T) {
		require.NoError(t, g.Create(&domain.Source{
			BaseModel: domain.BaseModel{ID: "paused"}, Type: domain.SourceGenericHTML,
			BaseURL: "https://paused.example.com", Status: domain.SourcePaused,
		}).Error)
		require.NoError(t, newDBReadiness(ctx, dbFn).CheckHealth())
	})

	t.Run("unreachable database is not ready", func(t *testing.T) {
		down, err := gorm.Open(postgres.Open("host=127.0.0.1 port=1 user=x dbname=x sslmode=disable connect_timeout=1"), &gorm.Config{DisableAutomaticPing: true})
		require.NoError(t, err)
		start := time.Now()
		err = newDBReadiness(ctx, func(context.Context, bool) *gorm.DB { return down }).CheckHealth()
		require.ErrorContains(t, err, "database ping")
		require.Less(t, time.Since(start), readinessPingTimeout+time.Second)
	})

	t.Run("closed pool is not ready", func(t *testing.T) {
		closed := open(t)
		sqlDB, err := closed.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
		err = newDBReadiness(ctx, func(context.Context, bool) *gorm.DB { return closed }).CheckHealth()
		require.ErrorContains(t, err, "database ping")
	})
}
