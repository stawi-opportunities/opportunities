//go:build integration

package domain_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The SQL and Go forms of the deadline rule give the same answer at every
// boundary, whatever the session's time zone.
func TestDeadlineOpenSQL_AgreesWithGo(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	for _, zone := range []string{"UTC", "Africa/Nairobi", "America/Los_Angeles"} {
		conn, err := db.Conn(ctx)
		require.NoError(t, err)
		_, err = conn.ExecContext(ctx, `SELECT set_config('TimeZone', $1, false)`, zone)
		require.NoError(t, err)
		for _, tc := range deadlineCases {
			t.Run(zone+"/"+tc.name, func(t *testing.T) {
				d, now := tc.times(t)
				var open bool
				require.NoError(t, conn.QueryRowContext(ctx,
					`SELECT `+domain.DeadlineOpenSQLAt("l.deadline", "$2::timestamptz")+
						` FROM (SELECT $1::timestamptz AS deadline) l`, d, now).Scan(&open))
				require.Equal(t, tc.open, open)
				require.Equal(t, domain.DeadlineOpen(d, now), open)
			})
		}
		_, err = conn.ExecContext(ctx, `RESET TimeZone`)
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	}
}
