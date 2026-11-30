//go:build integration

package adminaudit_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Paging on (created_at, id) never skips entries that share a timestamp.
func TestListPagesWithoutSkippingTies(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	repo := adminaudit.NewRepository(func(context.Context, bool) *gorm.DB { return g })
	at := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"e1", "e2", "e3", "e4", "e5"} {
		e, err := adminaudit.NewEntry(adminaudit.Change{ActorID: "p1", Action: "x", ResourceType: "setting"})
		require.NoError(t, err)
		e.ID, e.CreatedAt = id, at
		require.NoError(t, g.Create(e).Error)
	}
	seen := map[string]bool{}
	f := adminaudit.Filter{Limit: 2}
	for page := 0; page < 5; page++ {
		got, err := repo.List(ctx, f)
		require.NoError(t, err)
		if len(got) == 0 {
			break
		}
		for _, e := range got {
			require.False(t, seen[e.ID], "duplicate %s", e.ID)
			seen[e.ID] = true
		}
		last := got[len(got)-1]
		f.Before, f.BeforeID = last.CreatedAt, last.ID
	}
	require.Len(t, seen, 5)
}
