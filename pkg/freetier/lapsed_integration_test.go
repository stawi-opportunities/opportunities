//go:build integration

package freetier_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// A subscriber whose period ended without renewal is demoted to free by
// FinalizeExpiredPaidAccess and then gets the free tier, although the
// demotion keeps the subscription id; a current subscriber stays paid.
func TestSQLTier_LapsedSubscriberIsFree(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	repo := repository.NewCandidateRepository(func(context.Context, bool) *gorm.DB { return g })
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription, subscription_id, plan_id, current_period_end)
		VALUES ('lapsed', 'lapsed-p', 'paid', 'sub_old', 'starter', $1), ('current', 'current-p', 'paid', 'sub_new', 'starter', $2)`,
		time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	require.NoError(t, err)
	tier := freetier.SQLTier{DB: db}

	paid, err := tier.Paid(ctx, "lapsed-p")
	require.NoError(t, err)
	require.True(t, paid, "paid until the expiry sweep runs")

	n, err := repo.FinalizeExpiredPaidAccess(ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	var sub, subID string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT subscription, subscription_id FROM candidate_profiles WHERE id = 'lapsed'`).Scan(&sub, &subID))
	require.Equal(t, "free", sub)

	for _, subject := range []string{"lapsed", "lapsed-p"} {
		paid, err = tier.Paid(ctx, subject)
		require.NoError(t, err)
		require.False(t, paid, "a lapsed subscriber (subscription id %q kept) is free", subID)
	}
	paid, err = tier.Paid(ctx, "current-p")
	require.NoError(t, err)
	require.True(t, paid)
}
