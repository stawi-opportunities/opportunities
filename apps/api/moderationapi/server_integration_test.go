//go:build integration

package moderationapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/frametests/deps/testpostgres"
	"github.com/pitabwire/frame/v3/frametests/rlstest"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	adminv1 "github.com/stawi-opportunities/opportunities/apps/api/gen/opportunities/admin/v1"
	"github.com/stawi-opportunities/opportunities/apps/api/gen/opportunities/admin/v1/adminv1connect"
	"github.com/stawi-opportunities/opportunities/apps/api/moderationapi"
	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

const partition = "p-cv"

// tenant is fresh for each test: the suite's tests share one database.
var tenant = "t-cv"

// systemService is the system principal allowed match-all reads (as
// matching's process allowlists its own).
const systemService = "moderation-test"

type ServerSuite struct {
	frametests.FrameBaseTestSuite
}

func TestServerSuite(t *testing.T) { suite.Run(t, new(ServerSuite)) }

func (s *ServerSuite) SetupSuite() {
	s.InitResourceFunc = func(_ context.Context) []definition.TestResource {
		return []definition.TestResource{testpostgres.NewWithOpts("moderationapi", definition.WithUserName("test"))}
	}
	s.FrameBaseTestSuite.SetupSuite()
}

type env struct {
	keto  *fakeKeto
	url   string
	audit *recordAudit
}

// recordAudit is the admin audit log stand-in: it keeps every change, or
// refuses them all when fail is set.
type recordAudit struct {
	mu      sync.Mutex
	fail    bool
	changes []adminaudit.Change
}

func (a *recordAudit) Record(_ context.Context, c adminaudit.Change) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return errors.New("audit log down")
	}
	a.changes = append(a.changes, c)
	return nil
}

func (a *recordAudit) setFail(v bool) { a.mu.Lock(); a.fail = v; a.mu.Unlock() }

func (a *recordAudit) take() []adminaudit.Change {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.changes
	a.changes = nil
	return out
}

// start serves the Connect handler through the production interceptor chain
// (authn, tenancy claims, Plane-1 tenancy access, function permissions) over a
// real Postgres repository.
func (s *ServerSuite) start(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	depOpts := definition.NewDependancyOption("moderationapi", "modapi_", s.Resources())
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

	tenant = "t-" + util.IDString()
	keto := &fakeKeto{}
	audit := &recordAudit{}
	srv := &moderationapi.Server{
		Contacts: moderation.NewAlertContactRepository(ctx, pool, svc.WorkManager()),
		Roles:    moderationapi.NewKetoRoleHolders(keto),
		Audit:    audit,
	}
	path, h, err := moderationapi.NewHandler(ctx, srv, fakeAuthn{}, keto)
	require.NoError(t, err)
	require.Equal(t, "/"+adminv1connect.OpportunitiesAdminServiceName+"/", path)
	hs := httptest.NewServer(h)
	t.Cleanup(hs.Close)
	return &env{keto: keto, url: hs.URL, audit: audit}
}

func client(e *env, tok string) adminv1connect.OpportunitiesAdminServiceClient {
	auth := connect.ClientInterceptor(func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok && tok != "" {
				info.RequestHeader().Set("Authorization", "Bearer "+tok)
			}
			return next(ctx, spec)
		}
	})
	c := connect.NewClient(connecthttp.NewTransport(http.DefaultClient, e.url), auth)
	return adminv1connect.NewOpportunitiesAdminServiceClient(c)
}

func code(err error) connect.Code {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code()
	}
	return connect.CodeUnknown
}

func (s *ServerSuite) TestAccessByRole() {
	t := s.T()
	e := s.start(t)
	for _, role := range []string{"owner", "admin", "moderator", "member"} {
		e.keto.grantRole(tenant, partition, role+"-1", role)
	}
	// A moderator of another partition holds the role there, not here.
	e.keto.grantRole(tenant, "p-other", "mod-elsewhere", "moderator")

	cases := []struct {
		name string
		tok  string
		want connect.Code
	}{
		{"owner", token(tenant, partition, "owner-1", "owner"), 0},
		{"admin", token(tenant, partition, "admin-1", "admin"), 0},
		{"moderator", token(tenant, partition, "moderator-1", "moderator"), 0},
		{"member", token(tenant, partition, "member-1", "member"), connect.CodePermissionDenied},
		{"moderator of another partition, token for this one", token(tenant, partition, "mod-elsewhere", "moderator"), connect.CodePermissionDenied},
		{"no token", "", connect.CodeUnauthenticated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := client(e, tc.tok)
			_, err := c.ListAlertContacts(t.Context(), &adminv1.ListAlertContactsRequest{})
			_, setErr := c.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: []string{"c1"}})
			_, chkErr := c.CheckModerationSetup(t.Context(), &adminv1.CheckModerationSetupRequest{})
			if tc.want == 0 {
				require.NoError(t, err)
				require.NoError(t, setErr)
				require.NoError(t, chkErr)
				return
			}
			require.Equal(t, tc.want, code(err), "list: %v", err)
			require.Equal(t, tc.want, code(setErr), "set: %v", setErr)
			require.Equal(t, tc.want, code(chkErr), "check: %v", chkErr)
		})
	}
}

func (s *ServerSuite) TestSetAndList_ScopedToCallersPartition() {
	t := s.T()
	e := s.start(t)
	e.keto.grantRole(tenant, partition, "mod-1", "moderator")
	e.keto.grantRole(tenant, "p-other", "adm-2", "admin")
	here := client(e, token(tenant, partition, "mod-1", "moderator"))
	there := client(e, token(tenant, "p-other", "adm-2", "admin"))

	set, err := here.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: []string{"c1", "c2"}})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1", "c2"}, set.GetContactIds())
	require.Len(t, set.GetContacts(), 2)
	for _, c := range set.GetContacts() {
		require.NotNil(t, c.GetCreatedAt())
	}

	got, err := here.ListAlertContacts(t.Context(), &adminv1.ListAlertContactsRequest{})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"c1", "c2"}, got.GetContactIds())

	other, err := there.ListAlertContacts(t.Context(), &adminv1.ListAlertContactsRequest{})
	require.NoError(t, err)
	require.Empty(t, other.GetContactIds(), "another partition's admin sees none of this partition's contacts")

	cleared, err := here.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{})
	require.NoError(t, err)
	require.Empty(t, cleared.GetContactIds())
}

func (s *ServerSuite) TestSet_RejectsInvalidIDs() {
	t := s.T()
	e := s.start(t)
	e.keto.grantRole(tenant, partition, "adm-1", "admin")
	c := client(e, token(tenant, partition, "adm-1", "admin"))

	many := make([]string, 51)
	for i := range many {
		many[i] = "c" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	for name, ids := range map[string][]string{
		"empty id":     {""},
		"bad chars":    {"c1; drop"},
		"duplicates":   {"c1", "c1"},
		"too many ids": many,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: ids})
			require.Equal(t, connect.CodeInvalidArgument, code(err), "%v", err)
		})
	}
}

func (s *ServerSuite) TestCheckModerationSetup() {
	t := s.T()
	e := s.start(t)
	e.keto.grantRole(tenant, partition, "mod-1", "moderator")
	c := client(e, token(tenant, partition, "mod-1", "moderator"))

	res, err := c.CheckModerationSetup(t.Context(), &adminv1.CheckModerationSetupRequest{})
	require.NoError(t, err)
	require.Equal(t, commonv1.ProbeResult_INCOMPLETE, res.GetState())
	require.Contains(t, res.GetMessage(), "alert contact")

	_, err = c.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: []string{"c1"}})
	require.NoError(t, err)
	res, err = c.CheckModerationSetup(t.Context(), &adminv1.CheckModerationSetupRequest{})
	require.NoError(t, err)
	require.Equal(t, commonv1.ProbeResult_COMPLETE, res.GetState(), res.GetMessage())

	e.keto.listErr = errors.New("keto down")
	res, err = c.CheckModerationSetup(t.Context(), &adminv1.CheckModerationSetupRequest{})
	require.NoError(t, err)
	require.Equal(t, commonv1.ProbeResult_ERROR, res.GetState())
}

// The check's role-holder rule, apart from who may call it.
func TestKetoRoleHolders(t *testing.T) {
	cases := []struct {
		name string
		role string
		want bool
	}{
		{"owner", "owner", true},
		{"admin", "admin", true},
		{"moderator", "moderator", true},
		{"member only", "member", false},
		{"viewer only", "viewer", false},
		{"nobody", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := &fakeKeto{}
			if tc.role != "" {
				k.grantRole(tenant, partition, "p1", tc.role)
			}
			k.grantRole(tenant, "p-other", "p2", "moderator")
			got, err := moderationapi.NewKetoRoleHolders(k).HasModerator(t.Context(), tenant, partition)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// Every change to the alert contacts is in the admin audit log: who, which
// partition, the list before and after (intent before the change, outcome
// after, as for the other admin writes outside the crawl database).
func (s *ServerSuite) TestSetAlertContacts_IsAudited() {
	t := s.T()
	e := s.start(t)
	e.keto.grantRole(tenant, partition, "mod-1", "moderator")
	c := client(e, token(tenant, partition, "mod-1", "moderator"))

	_, err := c.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: []string{"c1"}})
	require.NoError(t, err)
	e.audit.take()
	_, err = c.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: []string{"c2", "c1"}})
	require.NoError(t, err)

	got := e.audit.take()
	require.Len(t, got, 2)
	intent, outcome := got[0], got[1]
	for _, ch := range got {
		require.Equal(t, "mod-1", ch.ActorID)
		require.Equal(t, "alert_contacts.set", ch.Action)
		require.Equal(t, "alert_contacts", ch.ResourceType)
		require.Equal(t, tenant+"/"+partition, ch.ResourceID)
	}
	require.Equal(t, adminaudit.PhaseIntent, intent.Phase)
	require.Equal(t, []string{"c1"}, intent.Before)
	require.Equal(t, []string{"c2", "c1"}, intent.After)
	require.Equal(t, adminaudit.PhaseOutcome, outcome.Phase)
	require.ElementsMatch(t, []string{"c1", "c2"}, outcome.After)
}

// No audit record, no change.
func (s *ServerSuite) TestSetAlertContacts_RefusedWhenTheAuditLogIsDown() {
	t := s.T()
	e := s.start(t)
	e.keto.grantRole(tenant, partition, "adm-1", "admin")
	c := client(e, token(tenant, partition, "adm-1", "admin"))
	_, err := c.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: []string{"c1"}})
	require.NoError(t, err)

	e.audit.setFail(true)
	_, err = c.SetAlertContacts(t.Context(), &adminv1.SetAlertContactsRequest{ContactIds: []string{"c9"}})
	require.Equal(t, connect.CodeUnavailable, code(err), "%v", err)
	e.audit.setFail(false)
	got, err := c.ListAlertContacts(t.Context(), &adminv1.ListAlertContactsRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{"c1"}, got.GetContactIds())
}
