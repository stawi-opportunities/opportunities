//go:build integration

package catalogfix_test

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/stretchr/testify/require"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/migrate"
	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The fixture runs where the setup Job runs it: on the matching service's
// Frame pool after migrate.Run, under the system principal, including in a
// secure tenancy mode that refuses claimless statements.
func TestRun_OnTheSetupJobPool(t *testing.T) {
	t.Setenv("FRAME_TENANCY_SECURITY_MODE", "hybrid")
	ctx := context.Background()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)

	var cfg candidatesconfig.CandidatesConfig
	cfg.DatabasePrimaryURL = []string{testhelpers.PostgresDSN(t, ctx)}
	cfg.DatabaseMigrationPath = filepath.Join(filepath.Dir(file), "..", "..", "apps", "matching", "migrations", "0001")
	cfg.DoSetup = true

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("catalogfix-setup-test"),
		frame.WithConfig(&cfg),
		frame.WithSystemPrincipalAllowGlobal(migrate.SystemPrincipalService),
		frame.WithDatastore(),
	)
	defer svc.Stop(ctx)
	require.NoError(t, migrate.Run(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath()))

	fixCtx := migrate.SystemScope(ctx, "catalog data fixture")
	db := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(fixCtx, false)
	require.NoError(t, db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, country, region, apply_url)
		VALUES ('c1', 's1', 'job', 'ACCOUNTANT &amp; ADMIN', 'AD', 'Andorra', 'https://x.test/1')`).Error)

	rep, err := catalogfix.Run(fixCtx, db)
	require.NoError(t, err)
	require.Equal(t, catalogfix.Report{Titles: 1, Locations: 1, Categories: 1}, rep)

	var title string
	require.NoError(t, db.Raw(`SELECT title FROM opportunities WHERE canonical_id = 'c1'`).Scan(&title).Error)
	require.Equal(t, "Accountant & Admin", title)
}
