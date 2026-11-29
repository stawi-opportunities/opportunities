package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// WorkspaceSuite covers employer workspaces end to end over Connect. Dev
// identity headers stand in for the JWT; the workspace interceptor,
// membership, roles and partition binding are the production ones, under
// the fail-closed RLS policy.
type WorkspaceSuite struct {
	ATSBaseTestSuite
}

func TestWorkspaceSuite(t *testing.T) {
	suite.Run(t, new(WorkspaceSuite))
}

type hireServer struct {
	url  string
	http *http.Client
}

func (s *WorkspaceSuite) start(t *testing.T) (context.Context, *Deps, hireServer) {
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{AllowDevHeaders: true, Idempotency: deps.Idempotency})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return ctx, deps, hireServer{url: srv.URL, http: srv.Client()}
}

// as is a client for a signed-in Stawi CV profile: every user's token is
// for the Stawi CV partition; workspace ("" for none) is X-Workspace-Id.
func (h hireServer) as(profile, workspace string) atsv1connect.AtsServiceClient {
	ic := connect.ClientInterceptor(func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("X-Profile-ID", profile)
				info.RequestHeader().Set("X-Tenant-ID", "stawicv-tenant")
				info.RequestHeader().Set("X-Partition-ID", "stawicv-partition")
				if workspace != "" {
					info.RequestHeader().Set(handlers.WorkspaceHeader, workspace)
				}
			}
			return next(ctx, spec)
		}
	})
	return atsv1connect.NewAtsServiceClient(connect.NewClient(connecthttp.NewTransport(h.http, h.url), ic))
}

func code(err error) connect.Code { return connect.CodeOf(err) }

// Sign up → workspace → first job, and nobody else can reach it.
func (s *WorkspaceSuite) TestWorkspace_IsolatesEmployers() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	alice, bob := "alice-"+util.IDString(), "bob-"+util.IDString()

	// Before a workspace, employer RPCs are refused.
	_, err := srv.as(alice, "").ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err), "no workspace, no employer API")

	a, err := srv.as(alice, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "  Acme   Ltd "})
	require.NoError(t, err)
	require.True(t, a.GetCreated())
	require.Equal(t, "Acme Ltd", a.GetWorkspace().GetName())
	require.Equal(t, "owner", a.GetWorkspace().GetRole())
	require.NotEqual(t, "stawicv-partition", a.GetWorkspace().GetPartitionId(), "a workspace has its own partition")
	again, err := srv.as(alice, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "acme ltd"})
	require.NoError(t, err)
	require.False(t, again.GetCreated(), "the same name again is the same workspace")
	require.Equal(t, a.GetWorkspace().GetId(), again.GetWorkspace().GetId())
	require.Len(t, deps.Partitions.Created, 1, "one tenancy partition")

	b, err := srv.as(bob, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Acme Ltd"})
	require.NoError(t, err)
	require.NotEqual(t, a.GetWorkspace().GetId(), b.GetWorkspace().GetId(), "names are per owner")

	aliceWS := srv.as(alice, a.GetWorkspace().GetId())
	job, err := aliceWS.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Backend engineer"})
	require.NoError(t, err)
	require.Equal(t, a.GetWorkspace().GetPartitionId(), job.GetJob().GetPartitionId(), "the job is in the workspace partition")
	_, err = aliceWS.PublishJob(ctx, &atsv1.PublishJobRequest{Id: job.GetJob().GetId()})
	require.NoError(t, err)

	// Bob naming Alice's workspace is refused, and his own sees nothing of hers.
	_, err = srv.as(bob, a.GetWorkspace().GetId()).ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err), "a header naming someone else's workspace is refused")
	list, err := srv.as(bob, b.GetWorkspace().GetId()).ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.NoError(t, err)
	require.Empty(t, list.GetJobs())
	_, err = srv.as(bob, b.GetWorkspace().GetId()).GetJob(ctx, &atsv1.GetJobRequest{Id: job.GetJob().GetId()})
	require.Equal(t, connect.CodeNotFound, code(err))
	_, err = srv.as(bob, "no-such-workspace").ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err))

	mine, err := srv.as(alice, "").ListMyWorkspaces(ctx, &atsv1.ListMyWorkspacesRequest{})
	require.NoError(t, err)
	require.Len(t, mine.GetWorkspaces(), 1)

	// A candidate applies to the listed job; the application lands in
	// Alice's workspace and nobody else's.
	seeker := "seeker-" + util.IDString()
	applied, err := srv.as(seeker, "").ApplyToJob(ctx, &atsv1.ApplyToJobRequest{JobId: job.GetJob().GetId(), Consent: true})
	require.NoError(t, err)
	require.True(t, applied.GetCreated())
	pipeline, err := aliceWS.ListApplications(ctx, &atsv1.ListApplicationsRequest{JobId: job.GetJob().GetId()})
	require.NoError(t, err)
	require.Len(t, pipeline.GetApplications(), 1)
}

func (s *WorkspaceSuite) TestWorkspace_RolesInviteAndAccept() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner, recruiter, interviewer, outsider := "own-"+util.IDString(), "rec-"+util.IDString(), "int-"+util.IDString(), "out-"+util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Globex"})
	require.NoError(t, err)
	wsID := ws.GetWorkspace().GetId()
	own := srv.as(owner, wsID)

	invite := func(email, role string) string {
		r, err := own.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: email, Role: role})
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(r.GetInviteUrl(), "https://stawicv.test/ats/invite?token="))
		u, err := url.Parse(r.GetInviteUrl())
		require.NoError(t, err)
		return u.Query().Get("token")
	}
	recToken := invite("Recruiter@Example.com", "recruiter")
	intToken := invite("interviewer@example.com", "interviewer")

	// The invite email is queued (to the address: the invitee may have no profile).
	s.requireInviteEmail(ctx, deps, "recruiter@example.com")

	// Until they accept, they are outsiders.
	_, err = srv.as(recruiter, wsID).ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err))

	acc, err := srv.as(recruiter, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: recToken})
	require.NoError(t, err)
	require.Equal(t, wsID, acc.GetWorkspace().GetId())
	require.Equal(t, "recruiter", acc.GetWorkspace().GetRole())
	_, err = srv.as(outsider, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: recToken})
	require.Equal(t, connect.CodeNotFound, code(err), "an invite works once")
	_, err = srv.as(outsider, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: strings.Repeat("A", 43)})
	require.Equal(t, connect.CodeNotFound, code(err), "a guessed token is refused")
	_, err = srv.as(interviewer, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: intToken})
	require.NoError(t, err)

	rec, intv := srv.as(recruiter, wsID), srv.as(interviewer, wsID)
	// The role matrix (from ats.proto role_bindings).
	job, err := rec.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Analyst"})
	require.NoError(t, err, "a recruiter runs hiring")
	_, err = intv.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Nope"})
	require.Equal(t, connect.CodePermissionDenied, code(err), "an interviewer cannot create jobs")
	_, err = intv.PublishJob(ctx, &atsv1.PublishJobRequest{Id: job.GetJob().GetId()})
	require.Equal(t, connect.CodePermissionDenied, code(err))
	_, err = intv.ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.NoError(t, err, "an interviewer sees the jobs")
	_, err = rec.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "x@example.com", Role: "owner"})
	require.Equal(t, connect.CodePermissionDenied, code(err), "only owners manage members")
	members, err := intv.ListMembers(ctx, &atsv1.ListMembersRequest{})
	require.NoError(t, err)
	require.Len(t, members.GetMembers(), 3)

	// Owners: cannot leave the workspace ownerless.
	_, err = own.RemoveMember(ctx, &atsv1.RemoveMemberRequest{ProfileId: owner})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = own.ChangeMemberRole(ctx, &atsv1.ChangeMemberRoleRequest{ProfileId: owner, Role: "recruiter"})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = own.ChangeMemberRole(ctx, &atsv1.ChangeMemberRoleRequest{ProfileId: interviewer, Role: "recruiter"})
	require.NoError(t, err)
	_, err = intv.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Promoted"})
	require.NoError(t, err, "the new role applies at once")
	_, err = own.RemoveMember(ctx, &atsv1.RemoveMemberRequest{ProfileId: recruiter})
	require.NoError(t, err)
	_, err = rec.ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err), "a removed member is out at once")

	// Revoked and expired invites cannot be redeemed.
	revoked := invite("later@example.com", "interviewer")
	invites, err := own.ListInvites(ctx, &atsv1.ListInvitesRequest{})
	require.NoError(t, err)
	for _, inv := range invites.GetInvites() {
		if inv.GetEmail() == "later@example.com" {
			_, err = own.RevokeInvite(ctx, &atsv1.RevokeInviteRequest{Id: inv.GetId()})
			require.NoError(t, err)
		}
	}
	_, err = srv.as(outsider, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: revoked})
	require.Equal(t, connect.CodeNotFound, code(err))
	expired := invite("old@example.com", "interviewer")
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).Table(models.WorkspaceInvite{}.TableName()).
		Where("email = ?", "old@example.com").Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err = srv.as(outsider, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: expired})
	require.Equal(t, connect.CodeNotFound, code(err), "an expired invite is refused")

	_, err = own.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "not an email", Role: "recruiter"})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = own.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "a@example.com", Role: "admin"})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
}

func (s *WorkspaceSuite) TestCreateWorkspace_LimitsAndValidation() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	u := srv.as("busy-"+util.IDString(), "")
	_, err := u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: " "})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Bad\u0007Name"})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	for i := range business.WorkspaceCreateLimit {
		_, err = u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Co " + string(rune('A'+i))})
		require.NoError(t, err)
	}
	_, err = u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "One too many"})
	require.Equal(t, connect.CodeResourceExhausted, code(err))

	// Tenancy down: nothing is half-created.
	deps.Partitions.Fail = models.ErrUnavailable
	v := srv.as("later-"+util.IDString(), "")
	_, err = v.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Initech"})
	require.Equal(t, connect.CodeUnavailable, code(err))
	mine, err := v.ListMyWorkspaces(ctx, &atsv1.ListMyWorkspacesRequest{})
	require.NoError(t, err)
	require.Empty(t, mine.GetWorkspaces())
}

// Rows from before workspaces (all employers shared the Stawi CV
// partition) are adopted into a "Legacy workspace" owned by their first
// job creator; nobody else gains access.
func (s *WorkspaceSuite) TestAdoptLegacyWorkspace() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	tenant, part := "legacy-t-"+util.IDString(), "legacy-p"
	first, second := "first-"+util.IDString(), "second-"+util.IDString()
	for _, who := range []string{first, second, first} {
		_, err := deps.Svc.CreateJob(ClaimsContext(ctx, tenant, part, who), business.CreateJobInput{Title: "Old job"})
		require.NoError(t, err)
	}
	owner := s.OwnerDatastore(t, deps)
	adopted, err := repository.AdoptLegacyWorkspace(ctx, owner, tenant, part)
	require.NoError(t, err)
	require.True(t, adopted)
	again, err := repository.AdoptLegacyWorkspace(ctx, owner, tenant, part)
	require.NoError(t, err)
	require.False(t, again, "idempotent")

	rows, err := deps.Svc.ListMyWorkspaces(CandidateContext(ctx, first))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, models.RoleOwner, rows[0].Role)
	require.Equal(t, part, rows[0].Workspace.PartitionID)
	rows, err = deps.Svc.ListMyWorkspaces(CandidateContext(ctx, second))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, models.RoleRecruiter, rows[0].Role)
	rows, err = deps.Svc.ListMyWorkspaces(CandidateContext(ctx, "stranger"))
	require.NoError(t, err)
	require.Empty(t, rows)

	none, err := repository.AdoptLegacyWorkspace(ctx, owner, "empty-t-"+util.IDString(), "empty-p")
	require.NoError(t, err)
	require.False(t, none, "no legacy rows, no workspace")
}

func (s *WorkspaceSuite) requireInviteEmail(ctx context.Context, deps *Deps, email string) {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND payload_json LIKE ?", models.OutboxKindWorkspaceInvite, "%"+email+"%").Find(&rows).Error)
	require.Len(t, rows, 1, "one invite email to %s", email)
	require.Contains(t, rows[0].PayloadJSON, "https://stawicv.test/ats/invite?token=")
}
