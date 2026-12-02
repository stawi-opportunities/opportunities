//go:build integration

package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The latest run carries its error code (authorization_pending,
// robots_disallowed) and the 7-day yield sums every recent run.
func TestSourceRunHealthByID(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	db := func(context.Context, bool) *gorm.DB { return g }
	now := time.Now().UTC()
	require.NoError(t, g.Exec(`INSERT INTO crawl_runs (id, source_id, status, scheduled_at, started_at, jobs_found, jobs_emitted, error_code)
		VALUES ('r1','s1','completed',?,?,10,8,''), ('r2','s1','failed',?,?,0,0,'robots_disallowed'),
		       ('r3','s2','failed',?,?,0,0,'authorization_pending'), ('r0','s1','completed',?,?,99,99,'')`,
		now.Add(-2*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour), now.Add(-time.Hour),
		now.Add(-time.Hour), now.Add(-time.Hour), now.Add(-30*24*time.Hour), now.Add(-30*24*time.Hour)).Error)

	h, err := repository.SourceRunHealthByID(ctx, db, nil)
	require.NoError(t, err)
	require.Equal(t, "robots_disallowed", h["s1"].LastErrorCode)
	require.Equal(t, "r2", h["s1"].LastRunID)
	require.EqualValues(t, 2, h["s1"].Runs7d, "the 30-day-old run is outside the window")
	require.EqualValues(t, 1, h["s1"].Failed7d)
	require.EqualValues(t, 8, h["s1"].Emitted7d)
	require.Equal(t, "authorization_pending", h["s2"].LastErrorCode)

	only, err := repository.SourceRunHealthByID(ctx, db, []string{"s2"})
	require.NoError(t, err)
	require.Len(t, only, 1)

	counts, err := repository.SourceListingCounts(ctx, db, []string{"s1"})
	require.NoError(t, err)
	require.Zero(t, counts["s1"])
}
