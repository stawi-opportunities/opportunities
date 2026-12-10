//go:build integration

package catalogfix_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestClaim_RecordsEachRowOncePerFixture(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)

	r := catalogfix.Repair{Fixture: "test/v1", CanonicalID: "c1", Action: "rewrite",
		Before: map[string]string{"title": "a"}, After: map[string]string{"title": "b"}, Reason: "test"}

	var wg sync.WaitGroup
	won := make(chan bool, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := catalogfix.Claim(g.WithContext(ctx), r)
			require.NoError(t, err)
			won <- ok
		}()
	}
	wg.Wait()
	close(won)
	wins := 0
	for ok := range won {
		if ok {
			wins++
		}
	}
	require.Equal(t, 1, wins, "exactly one concurrent claim owns the change")

	// Another fixture may still change the same row, once.
	other := r
	other.Fixture = "test/v2"
	ok, err := catalogfix.Claim(g.WithContext(ctx), other)
	require.NoError(t, err)
	require.True(t, ok)

	var got catalogfix.RepairRecord
	require.NoError(t, g.Where("fixture = ? AND canonical_id = ?", "test/v1", "c1").First(&got).Error)
	require.Equal(t, "rewrite", got.Action)
	require.JSONEq(t, `{"title":"a"}`, string(got.Before))
	require.JSONEq(t, `{"title":"b"}`, string(got.After))
	require.Equal(t, "test", got.Reason)
}

func TestClaim_RolledBackChangeCanBeRetried(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	r := catalogfix.Repair{Fixture: "test/v1", CanonicalID: "c1", Action: "rewrite"}

	err = g.Transaction(func(tx *gorm.DB) error {
		ok, err := catalogfix.Claim(tx, r)
		require.NoError(t, err)
		require.True(t, ok)
		return gorm.ErrInvalidData // the change failed: the claim goes with it
	})
	require.ErrorIs(t, err, gorm.ErrInvalidData)

	ok, err := catalogfix.Claim(g, r)
	require.NoError(t, err)
	require.True(t, ok, "a rolled-back claim leaves the row to the next run")
}

func TestClaim_RefusesIncompleteRepair(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	for _, r := range []catalogfix.Repair{
		{CanonicalID: "c1", Action: "a"},
		{Fixture: "f", Action: "a"},
		{Fixture: "f", CanonicalID: "c1"},
	} {
		_, err := catalogfix.Claim(g, r)
		require.Error(t, err)
	}
}
