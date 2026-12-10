//go:build integration

package moderation_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/frametests/deps/testpostgres"
	"github.com/pitabwire/frame/v3/frametests/rlstest"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

// systemService is the system principal allowed match-all reads (as
// matching's process allowlists its own).
const systemService = "moderation-test"

type AlertContactsSuite struct {
	frametests.FrameBaseTestSuite
	// run prefixes tenant ids: the suite's tests share one database.
	run string
}

// tn is the tenant id name for this test.
func (s *AlertContactsSuite) tn(name string) string { return s.run + name }

func TestAlertContactsSuite(t *testing.T) {
	suite.Run(t, new(AlertContactsSuite))
}

func (s *AlertContactsSuite) SetupSuite() {
	s.InitResourceFunc = func(_ context.Context) []definition.TestResource {
		return []definition.TestResource{testpostgres.NewWithOpts("moderation", definition.WithUserName("test"))}
	}
	s.FrameBaseTestSuite.SetupSuite()
}

// repo builds the repository on a fresh database migrated with Schema().
func (s *AlertContactsSuite) repo(t *testing.T) (context.Context, moderation.AlertContactRepository) {
	t.Helper()
	ctx := t.Context()
	s.run = util.IDString() + "-"
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	depOpts := definition.NewDependancyOption("moderation", "mod_", s.Resources())
	res := depOpts.ByIsDatabase(ctx)
	require.NotNil(t, res)
	ds, cleanup, err := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err)
	t.Cleanup(func() { cleanup(ctx) })

	cfg, err := config.FromEnv[config.ConfigurationDefault]()
	require.NoError(t, err)
	cfg.LogLevel = "error"
	cfg.ServerPort = ""
	cfg.DatabasePrimaryURL = []string{ds.String()}
	cfg.DatabaseReplicaURL = []string{ds.String()}
	// The testcontainer user is a superuser, which bypasses RLS: rlstest
	// moves the application connections to a plain role after the
	// migration, so the tenancy policy Migrate installs is enforced.
	require.NoError(t, rlstest.CreateRole(ctx, ds.String()))
	rls := rlstest.New()
	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg),
		frame.WithTenancyProvider(rls),
		frame.WithTenancySecurityMode(tenancy.ModeHybrid),
		frame.WithSystemPrincipalAllowGlobal(systemService),
		frame.WithDatastore(), frametests.WithNoopDriver())
	t.Cleanup(func() { svc.Stop(ctx) })

	pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NotNil(t, pool)
	require.NoError(t, pool.Migrate(ctx, t.TempDir(), moderation.Schema()...))
	require.NoError(t, rlstest.GrantAll(ctx, ds.String()))
	rls.Enable()
	return ctx, moderation.NewAlertContactRepository(ctx, pool, svc.WorkManager())
}

func caller(ctx context.Context, tenant, partition string) context.Context {
	profile := util.IDString()
	c := &security.AuthenticationClaims{
		TenantID: tenant, PartitionID: partition, ProfileID: profile,
		RegisteredClaims: jwt.RegisteredClaims{Subject: profile},
	}
	return c.ClaimsToContext(ctx)
}

func ids(cs []*moderation.AlertContact) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.ContactID)
	}
	return out
}

func (s *AlertContactsSuite) TestReplace_SetsListAndIsIdempotent() {
	t := s.T()
	ctx, repo := s.repo(t)
	p := caller(ctx, s.tn("t1"), "p1")

	got, err := repo.Replace(p, []string{"c1", "c2"})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1", "c2"}, ids(got))

	again, err := repo.Replace(p, []string{"c2", "c1"})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1", "c2"}, ids(again))
	require.ElementsMatch(t, ids(got), ids(again))
	for i := range got {
		for j := range again {
			if got[i].ContactID == again[j].ContactID {
				require.Equal(t, got[i].ID, again[j].ID, "an unchanged contact keeps its row")
			}
		}
	}

	listed, err := repo.List(p)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1", "c2"}, ids(listed))
}

func (s *AlertContactsSuite) TestReplace_RemovesAndReAdds() {
	t := s.T()
	ctx, repo := s.repo(t)
	p := caller(ctx, s.tn("t1"), "p1")

	_, err := repo.Replace(p, []string{"c1", "c2"})
	require.NoError(t, err)
	got, err := repo.Replace(p, []string{"c2", "c3"})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c2", "c3"}, ids(got))

	got, err = repo.Replace(p, []string{"c1"})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1"}, ids(got), "a removed contact can be added again")

	got, err = repo.Replace(p, nil)
	require.NoError(t, err)
	require.Empty(t, got)
	listed, err := repo.List(p)
	require.NoError(t, err)
	require.Empty(t, listed)
}

func (s *AlertContactsSuite) TestPartitionsAreIsolated() {
	t := s.T()
	ctx, repo := s.repo(t)
	a := caller(ctx, s.tn("t1"), "p1")
	b := caller(ctx, s.tn("t1"), "p2")
	other := caller(ctx, s.tn("t2"), "p1")

	_, err := repo.Replace(a, []string{"c1"})
	require.NoError(t, err)
	_, err = repo.Replace(b, []string{"c2"})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		ctx  context.Context
		want []string
	}{
		"own partition":     {a, []string{"c1"}},
		"sibling partition": {b, []string{"c2"}},
		"other tenant":      {other, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := repo.List(tc.ctx)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.want, ids(got))
		})
	}

	// Clearing one partition leaves the other.
	_, err = repo.Replace(a, nil)
	require.NoError(t, err)
	got, err := repo.List(b)
	require.NoError(t, err)
	require.Equal(t, []string{"c2"}, ids(got))
}

func (s *AlertContactsSuite) TestContactIDsFor_ReadsAPartitionWithoutClaims() {
	t := s.T()
	ctx, repo := s.repo(t)
	_, err := repo.Replace(caller(ctx, s.tn("t1"), "p1"), []string{"c1", "c2"})
	require.NoError(t, err)

	// Background work runs as its process's system principal (matching's
	// drain: migrate.SystemScope).
	sys := tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{ServiceName: systemService, Reason: "test drain", AllowGlobal: true})
	got, err := repo.ContactIDsFor(sys, s.tn("t1"), "p1")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1", "c2"}, got)

	none, err := repo.ContactIDsFor(sys, s.tn("t1"), "p-none")
	require.NoError(t, err)
	require.Empty(t, none)
}

func (s *AlertContactsSuite) TestWithoutTenancyClaims_Refused() {
	t := s.T()
	ctx, repo := s.repo(t)
	_, err := repo.List(ctx)
	require.ErrorIs(t, err, moderation.ErrNoPartition)
	_, err = repo.Replace(ctx, []string{"c1"})
	require.ErrorIs(t, err, moderation.ErrNoPartition)
}

// Replace is all or nothing: an insert that fails leaves the previous set.
func (s *AlertContactsSuite) TestReplace_FailedInsertKeepsOldSet() {
	t := s.T()
	ctx, repo := s.repo(t)
	p := caller(ctx, s.tn("t1"), "p1")
	_, err := repo.Replace(p, []string{"c1", "c2"})
	require.NoError(t, err)

	// 65 characters: longer than the column, so the insert fails after the
	// removal of c1 and c2 ran.
	tooLong := strings.Repeat("x", 65)
	_, err = repo.Replace(p, []string{"c3", tooLong})
	require.Error(t, err)

	got, err := repo.List(p)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1", "c2"}, ids(got), "the failed replace changed nothing")
}
