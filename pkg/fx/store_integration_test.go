//go:build integration

package fx_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestStore_RatesOnPostgres(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(fx.Schema()...))
	store := fx.NewStore(func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) })

	now := noon
	primary, check := &fakeSource{}, &fakeSource{}
	r := fx.NewRefresher(store, primary, check, []string{"KES"}).WithClock(func() time.Time { return now })
	refresh := func(kes, ugx int64) fx.Result {
		t.Helper()
		primary.rates = map[string]fx.Observation{"KES": {Micros: kes, AsOf: now}, "UGX": {Micros: ugx, AsOf: now}}
		check.rates = primary.rates
		res, err := r.Refresh(ctx)
		require.NoError(t, err)
		return res
	}
	table := func() fx.Table {
		t.Helper()
		quotes, err := store.Quotes(ctx, now)
		require.NoError(t, err)
		return fx.NewTable(quotes, now)
	}

	first := refresh(130_000_000, 4_300_000_000)
	now = now.Add(24 * time.Hour)
	second := refresh(131_000_000, 5_300_000_000) // UGX jumped: held
	require.Len(t, second.Held, 1)

	kes, ok := table().Rate("KES")
	require.True(t, ok)
	require.Equal(t, second.RateID, kes.RateID)
	shown, ok := table().Shown("KES", first.RateID)
	require.True(t, ok, "yesterday's rate is honoured the day it is replaced")
	require.Equal(t, int64(130_000_000), shown.Micros)
	ugx, ok := table().Rate("UGX")
	require.True(t, ok, "the last accepted rate stays in use while a jump is held")
	require.Equal(t, first.RateID, ugx.RateID)

	now = now.Add(25 * time.Hour)
	_, ok = table().Shown("KES", first.RateID)
	require.False(t, ok)
	third := refresh(131_500_000, 5_350_000_000)
	require.Empty(t, third.Held, "both sources still show the jump a day later")
	ugx, _ = table().Rate("UGX")
	require.Equal(t, int64(5_350_000_000), ugx.Micros)

	now = now.Add(fx.MaxAge + time.Minute)
	_, ok = table().Rate("KES")
	require.False(t, ok, "three missed refreshes stop local amounts")
	last, err := store.Latest(ctx)
	require.NoError(t, err)
	require.Len(t, last, 2)

	// Old rows go, but never a currency's last accepted rate.
	require.NoError(t, store.Prune(ctx, now.Add(time.Hour)))
	var rows []fx.Record
	require.NoError(t, g.Find(&rows).Error)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Equal(t, third.RateID, row.SetID)
	}
}
