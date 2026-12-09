//go:build integration

package testhelpers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"testing"
	"time"

	framepool "github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/stretchr/testify/require"
)

// PostgresWithAppRole returns two handles on one freshly migrated database
// (the greenfield product schema): owner, as the container's superuser (for
// fixtures), and app, as a new role that is neither superuser nor BYPASSRLS
// and may only read and write the tables, so row-level security policies
// apply to it as they do to a production runtime role. Both go through a
// Frame pool.
func PostgresWithAppRole(t *testing.T, ctx context.Context) (owner, app *sql.DB) {
	t.Helper()
	dsn := PostgresDSN(t, ctx)
	owner = OpenFramePool(t, ctx, dsn)
	ApplyGreenfieldSchema(t, ctx, owner)

	suffix := make([]byte, 6)
	_, err := rand.Read(suffix)
	require.NoError(t, err)
	role := "app_rls_" + hex.EncodeToString(suffix)
	password := hex.EncodeToString(suffix) + "pw"
	for _, stmt := range []string{
		`CREATE ROLE ` + role + ` LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '` + password + `'`,
		`GRANT USAGE ON SCHEMA public TO ` + role,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO ` + role,
	} {
		_, err := owner.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	// Roles are cluster-wide (the container may be shared): drop it after.
	t.Cleanup(func() {
		_, _ = owner.ExecContext(context.Background(), `DROP OWNED BY `+role)
		_, _ = owner.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+role)
	})

	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.User = url.UserPassword(role, password)
	fp := framepool.NewPool(ctx, framepool.WithConnection(u.String(), false))
	require.NoError(t, fp.AddConnection(ctx, framepool.WithConnection(u.String(), false)))
	app, err = fp.DB(ctx, false).DB()
	require.NoError(t, err)
	t.Cleanup(func() { fp.Close(ctx) })
	require.Eventually(t, func() bool { return app.PingContext(ctx) == nil },
		30*time.Second, 250*time.Millisecond, "postgres ping as app role")
	var super, bypass bool
	require.NoError(t, app.QueryRowContext(ctx,
		`SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&super, &bypass))
	require.False(t, super || bypass, "the app role must be subject to RLS")
	return owner, app
}
