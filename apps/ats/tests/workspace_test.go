package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"gorm.io/gorm"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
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
	return h.asContact(profile, workspace, "")
}

// asContact is as, signed in with contact (the token's contact_id).
func (h hireServer) asContact(profile, workspace, contact string) atsv1connect.AtsServiceClient {
	ic := connect.ClientInterceptor(func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("X-Profile-ID", profile)
				if contact != "" {
					info.RequestHeader().Set("X-Contact-ID", contact)
				}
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
	deps.Emails.Verify(recruiter, "recruiter@example.com")
	deps.Emails.Verify(interviewer, "Interviewer@example.com")
	deps.Emails.Verify(outsider, "outsider@example.com")

	// The invite email is queued (to the address: the invitee may have no profile).
	s.requireInviteEmail(ctx, deps, "recruiter@example.com")

	// Until they accept, they are outsiders.
	_, err = srv.as(recruiter, wsID).ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err))

	// The link is bound to its addressee: someone else holding it (a
	// forwarded email, a leaked link) gets the answer an unknown link gets.
	_, err = srv.as(outsider, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: recToken})
	require.Equal(t, connect.CodePermissionDenied, code(err), "only the invited address may accept")
	require.Contains(t, err.Error(), "sign in with the email the invite was sent to")
	require.NotContains(t, err.Error(), "recruiter@example.com", "the invited address is not disclosed")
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
	// An invite link never makes an owner; an owner promotes a member.
	_, err = own.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "boss@example.com", Role: "owner"})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = own.ChangeMemberRole(ctx, &atsv1.ChangeMemberRoleRequest{ProfileId: interviewer, Role: "owner"})
	require.NoError(t, err)
}

// An address has one pending invite per workspace: inviting it again is
// AlreadyExists until the pending invite is revoked (or expires).
func (s *WorkspaceSuite) TestInvite_OnePendingInvitePerEmail() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner, mate := "own-"+util.IDString(), "mate-"+util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Umbrella"})
	require.NoError(t, err)
	own := srv.as(owner, ws.GetWorkspace().GetId())
	invite := func(role string) (*atsv1.InviteMemberResponse, error) {
		return own.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "mate@example.com", Role: role})
	}
	first, err := invite("interviewer")
	require.NoError(t, err)
	_, err = invite("recruiter")
	require.Equal(t, connect.CodeAlreadyExists, code(err), "a pending invite to the address exists")
	_, err = own.RevokeInvite(ctx, &atsv1.RevokeInviteRequest{Id: first.GetInvite().GetId()})
	require.NoError(t, err)
	second, err := invite("recruiter")
	require.NoError(t, err)
	u, err := url.Parse(second.GetInviteUrl())
	require.NoError(t, err)
	deps.Emails.Verify(mate, "mate@example.com")
	acc, err := srv.as(mate, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: u.Query().Get("token")})
	require.NoError(t, err)
	require.Equal(t, "recruiter", acc.GetWorkspace().GetRole())
}

// The daily invite caps hold under concurrency: per workspace and per
// inviting person across workspaces.
func (s *WorkspaceSuite) TestInvite_DailyCapsAreAtomic() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.WorkspacePerOwnerDaily, deps.Svc.WorkspaceOwnedMax = 100, 100
	owner := "cap-" + util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Cap Co"})
	require.NoError(t, err)
	own := srv.as(owner, ws.GetWorkspace().GetId())
	n := business.InviteLimit + 5
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = own.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: fmt.Sprintf("p%d@example.com", i), Role: "interviewer"})
		}()
	}
	wg.Wait()
	ok, limited := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case code(err) == connect.CodeResourceExhausted:
			limited++
		default:
			t.Fatalf("unexpected: %v", err)
		}
	}
	require.Equal(t, business.InviteLimit, ok)
	require.Equal(t, 5, limited)

	// Per inviter: spread over workspaces, the person's cap still holds.
	sent := business.InviteLimit
	for w := 0; sent < business.InviterDailyLimit; w++ {
		other, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), fmt.Sprintf("Cap Co %d", w))
		require.NoError(t, err)
		o := srv.as(owner, other.ID)
		for i := 0; i < business.InviteLimit && sent < business.InviterDailyLimit; i++ {
			_, err := o.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: fmt.Sprintf("w%d-%d@example.com", w, i), Role: "interviewer"})
			require.NoError(t, err)
			sent++
		}
		if w > 10 {
			break
		}
	}
	last, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), "Cap Co Last")
	require.NoError(t, err)
	_, err = srv.as(owner, last.ID).InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "one@example.com", Role: "interviewer"})
	require.Equal(t, connect.CodeResourceExhausted, code(err), "the inviter's daily cap spans workspaces")
}

func (s *WorkspaceSuite) TestCreateWorkspace_LimitsAndValidation() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	u := srv.as("busy-"+util.IDString(), "")
	_, err := u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: " "})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	for _, bad := range []string{
		"Bad\u0007Name", "<b>Acme</b>", `Acme "Ltd"`, "Acme & Sons", "O'Brien Co", "Acme`",
		"Acme https://evil.example", "www.evil.example", "evil.example", "Visit evil.co/login",
		"ceo@evil.example", "Acme\u200bLtd",
	} {
		_, err = u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: bad})
		require.Equal(t, connect.CodeInvalidArgument, code(err), bad)
	}
	for _, good := range []string{"Acme Ltd.", "Kamau Hardware (Thika)", "J. K. Builders", "Café Nairobi"} {
		_, _, err := business.NormalizeWorkspaceName(good)
		require.NoError(t, err, good)
	}
	for i := range business.WorkspaceCreateLimit {
		_, err = u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Co " + string(rune('A'+i))})
		require.NoError(t, err)
	}
	_, err = u.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "One too many"})
	require.Equal(t, connect.CodeResourceExhausted, code(err))

	// Tenancy down: nothing is half-created.
	deps.Partitions.Fail = fmt.Errorf("%w: down", models.ErrTenancy)
	v := srv.as("later-"+util.IDString(), "")
	_, err = v.CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Initech"})
	require.Equal(t, connect.CodeUnavailable, code(err))
	mine, err := v.ListMyWorkspaces(ctx, &atsv1.ListMyWorkspacesRequest{})
	require.NoError(t, err)
	require.Empty(t, mine.GetWorkspaces())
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

// Parallel creates cannot pass the per-owner limit together: the limit
// check and the reservation happen under one lock.
func (s *WorkspaceSuite) TestCreateWorkspace_ParallelRespectsLimits() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	owner := CandidateContext(ctx, "racer-"+util.IDString())
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = deps.Svc.CreateWorkspace(owner, fmt.Sprintf("Racer %c", 'A'+i))
		}()
	}
	wg.Wait()
	ok, limited := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, models.ErrRateLimited):
			limited++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	require.Equal(t, business.WorkspaceCreateLimit, ok)
	require.Equal(t, n-business.WorkspaceCreateLimit, limited)
	require.Len(t, deps.Partitions.Live, business.WorkspaceCreateLimit, "no partition for a refused create")

	// The global daily cap holds across owners too.
	var today int64
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).Model(&models.Workspace{}).
		Where("created_at >= ?", time.Now().Add(-24*time.Hour)).Count(&today).Error)
	deps.Svc.WorkspaceDailyCap = today + 1
	_, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, "x-"+util.IDString()), "Last One")
	require.NoError(t, err)
	_, _, err = deps.Svc.CreateWorkspace(CandidateContext(ctx, "y-"+util.IDString()), "Over Cap")
	require.ErrorIs(t, err, models.ErrRateLimited)
}

// A partition created for a workspace that then fails to be recorded is
// removed again, and the name is free to try again.
func (s *WorkspaceSuite) TestCreateWorkspace_RemovesOrphanPartition() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	owner := CandidateContext(ctx, "orphan-"+util.IDString())
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	// Tenancy answers after the reservation was lost (as if it expired).
	deps.Partitions.OnCreate = func() {
		require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).
			Where("status = ?", models.WorkspaceProvisioning).Delete(&models.Workspace{}).Error)
	}
	_, _, err := deps.Svc.CreateWorkspace(owner, "Orphan Co")
	require.ErrorIs(t, err, models.ErrConflict)
	require.Equal(t, deps.Partitions.Live, deps.Partitions.Removed, "the orphan partition was removed")

	deps.Partitions.OnCreate = nil
	ws, created, err := deps.Svc.CreateWorkspace(owner, "Orphan Co")
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, models.WorkspaceActive, ws.Status)
}

// The registry lives in its own partition: a request bound to a workspace
// partition cannot read it, and its rows never land in a workspace.
func (s *WorkspaceSuite) TestRegistry_IsItsOwnPartition() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	owner := "reg-" + util.IDString()
	ws, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), "Registry Co")
	require.NoError(t, err)
	require.Equal(t, TestRegistry.TenantID, ws.TenantID)
	require.Equal(t, TestRegistry.PartitionID, ws.PartitionID)
	require.NotEqual(t, ws.PartitionID, ws.DataPartitionID)

	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	inWorkspace := tenancy.WithClaims(ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, owner),
		&tenancy.Claims{TenantID: ws.DataTenantID, PartitionIDs: []string{ws.DataPartitionID}})
	var n int64
	require.NoError(t, pool.DB(inWorkspace, true).Model(&models.Workspace{}).Count(&n).Error)
	require.Zero(t, n, "RLS hides the registry from a workspace-bound request")
}

// A candidate reaches only their own application's interviews, whichever
// employer it is with; ids from another workspace or person are NotFound.
func (s *WorkspaceSuite) TestCandidateInterviews_OwnOnlyAcrossWorkspaces() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	seeker, stranger := "seek-"+util.IDString(), "str-"+util.IDString()
	type posted struct{ app, iv string }
	post := func(name string) posted {
		owner := "emp-" + util.IDString()
		ws, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), name)
		require.NoError(t, err)
		emp := ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, owner)
		_, err = deps.Svc.SetAvailability(emp, business.SetAvailabilityInput{Timezone: "UTC", Rules: everyDay()})
		require.NoError(t, err)
		j, err := deps.Svc.CreateJob(emp, business.CreateJobInput{Title: "Role at " + name})
		require.NoError(t, err)
		_, err = deps.Svc.PublishJob(emp, j.ID)
		require.NoError(t, err)
		a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, seeker), business.ApplyInput{JobID: j.ID, Consent: true})
		require.NoError(t, err)
		for _, st := range []string{models.StageScreen, models.StageInterview} {
			_, err = deps.Svc.Advance(emp, a.ID, st, "")
			require.NoError(t, err)
		}
		iv, err := deps.Svc.ProposeInterview(emp, business.ProposeInterviewInput{ApplicationID: a.ID, DurationMin: 30})
		require.NoError(t, err)
		return posted{app: a.ID, iv: iv.ID}
	}
	alpha, beta := post("Alpha Co"), post("Beta Co")
	me := srv.as(seeker, "")

	list, err := me.ListMyInterviews(ctx, &atsv1.ListMyInterviewsRequest{ApplicationId: alpha.app})
	require.NoError(t, err)
	require.Len(t, list.GetInterviews(), 1)
	require.Empty(t, list.GetInterviews()[0].GetPanel(), "the panel is the employer's")
	slots, err := me.ListMyInterviewSlots(ctx, &atsv1.ListMyInterviewSlotsRequest{ApplicationId: alpha.app, InterviewId: alpha.iv})
	require.NoError(t, err)
	require.NotEmpty(t, slots.GetSlots())
	first := slots.GetSlots()[0]

	// Mixing one employer's application with another's interview.
	_, err = me.ListMyInterviewSlots(ctx, &atsv1.ListMyInterviewSlotsRequest{ApplicationId: alpha.app, InterviewId: beta.iv})
	require.Equal(t, connect.CodeNotFound, code(err))
	_, err = me.BookMyInterview(ctx, &atsv1.BookMyInterviewRequest{ApplicationId: alpha.app, InterviewId: beta.iv, Start: first.GetStart(), End: first.GetEnd()})
	require.Equal(t, connect.CodeNotFound, code(err))
	// Someone else's application, even with the right ids.
	them := srv.as(stranger, "")
	_, err = them.ListMyInterviews(ctx, &atsv1.ListMyInterviewsRequest{ApplicationId: alpha.app})
	require.Equal(t, connect.CodeNotFound, code(err))
	_, err = them.ListMyInterviewSlots(ctx, &atsv1.ListMyInterviewSlotsRequest{ApplicationId: alpha.app, InterviewId: alpha.iv})
	require.Equal(t, connect.CodeNotFound, code(err))
	_, err = them.BookMyInterview(ctx, &atsv1.BookMyInterviewRequest{ApplicationId: alpha.app, InterviewId: alpha.iv, Start: first.GetStart(), End: first.GetEnd()})
	require.Equal(t, connect.CodeNotFound, code(err))
	// The employer-side interview RPCs stay closed to the candidate.
	_, err = me.ListInterviewSlots(ctx, &atsv1.ListInterviewSlotsRequest{InterviewId: alpha.iv})
	require.Equal(t, connect.CodePermissionDenied, code(err))

	booked, err := me.BookMyInterview(ctx, &atsv1.BookMyInterviewRequest{ApplicationId: alpha.app, InterviewId: alpha.iv, Start: first.GetStart(), End: first.GetEnd()})
	require.NoError(t, err)
	require.Equal(t, models.InterviewScheduled, booked.GetInterview().GetStatus())
	again, err := me.ListMyInterviewSlots(ctx, &atsv1.ListMyInterviewSlotsRequest{ApplicationId: alpha.app, InterviewId: alpha.iv})
	require.NoError(t, err)
	require.Empty(t, again.GetSlots(), "a booked interview offers no more times")
	// Beta's proposal is untouched.
	other, err := me.ListMyInterviews(ctx, &atsv1.ListMyInterviewsRequest{ApplicationId: beta.app})
	require.NoError(t, err)
	require.Equal(t, models.InterviewProposed, other.GetInterviews()[0].GetStatus())
}

// A rejected, hired or closed-job candidate cannot book: rejecting, hiring
// and closing the job cancel the proposed interviews, and the candidate
// calls refuse a closed application or job even if one were still
// proposed (probed by forcing it back).
func (s *WorkspaceSuite) TestCandidateInterviews_ClosedApplicationsCannotBook() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner := "emp-" + util.IDString()
	ws, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), "Closing Co")
	require.NoError(t, err)
	emp := ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, owner)
	_, err = deps.Svc.SetAvailability(emp, business.SetAvailabilityInput{Timezone: "UTC", Rules: everyDay()})
	require.NoError(t, err)
	j, err := deps.Svc.CreateJob(emp, business.CreateJobInput{Title: "Closing role"})
	require.NoError(t, err)
	_, err = deps.Svc.PublishJob(emp, j.ID)
	require.NoError(t, err)
	propose := func(seeker string) (appID, ivID string) {
		a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, seeker), business.ApplyInput{JobID: j.ID, Consent: true})
		require.NoError(t, err)
		for _, st := range []string{models.StageScreen, models.StageInterview} {
			_, err = deps.Svc.Advance(emp, a.ID, st, "")
			require.NoError(t, err)
		}
		iv, err := deps.Svc.ProposeInterview(emp, business.ProposeInterviewInput{ApplicationID: a.ID, DurationMin: 30})
		require.NoError(t, err)
		return a.ID, iv.ID
	}
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	status := func(ivID string) string {
		var iv models.Interview
		require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).Where("id = ?", ivID).First(&iv).Error)
		return iv.Status
	}
	reopen := func(ivID string) {
		require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).Table(models.Interview{}.TableName()).
			Where("id = ?", ivID).Update("status", models.InterviewProposed).Error)
	}
	book := func(seeker, appID, ivID string) error {
		me := srv.as(seeker, "")
		slots, err := me.ListMyInterviewSlots(ctx, &atsv1.ListMyInterviewSlotsRequest{ApplicationId: appID, InterviewId: ivID})
		if err != nil {
			return err
		}
		start, end := time.Now().Add(time.Hour).UTC().Format(time.RFC3339), time.Now().Add(90*time.Minute).UTC().Format(time.RFC3339)
		if len(slots.GetSlots()) > 0 {
			start, end = slots.GetSlots()[0].GetStart(), slots.GetSlots()[0].GetEnd()
		}
		_, err = me.BookMyInterview(ctx, &atsv1.BookMyInterviewRequest{ApplicationId: appID, InterviewId: ivID, Start: start, End: end})
		return err
	}

	rejected, hired, open := "rej-"+util.IDString(), "hire-"+util.IDString(), "open-"+util.IDString()
	rApp, rIV := propose(rejected)
	hApp, hIV := propose(hired)
	oApp, oIV := propose(open)

	_, err = deps.Svc.Advance(emp, rApp, models.StageRejected, "")
	require.NoError(t, err)
	require.Equal(t, models.InterviewCanceled, status(rIV), "rejecting cancels the proposal")
	_, _, err = deps.Svc.Hire(emp, hApp)
	require.NoError(t, err)
	require.Equal(t, models.InterviewCanceled, status(hIV), "hiring cancels the proposal")
	require.Equal(t, models.InterviewProposed, status(oIV), "another candidate's proposal stays")

	// Even forced back to proposed, a closed application cannot book.
	for seeker, ids := range map[string][2]string{rejected: {rApp, rIV}, hired: {hApp, hIV}} {
		reopen(ids[1])
		require.Equal(t, connect.CodeInvalidArgument, code(book(seeker, ids[0], ids[1])), seeker)
	}

	_, err = deps.Svc.CloseJob(emp, j.ID)
	require.NoError(t, err)
	require.Equal(t, models.InterviewCanceled, status(oIV), "closing the job cancels its proposals")
	reopen(oIV)
	require.Equal(t, connect.CodeInvalidArgument, code(book(open, oApp, oIV)), "a closed job cannot be booked")
}

// Only a person with a verified email may create a workspace.
func (s *WorkspaceSuite) TestCreateWorkspace_NeedsAVerifiedEmail() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	who := "unverified-" + util.IDString()
	deps.Emails.Unverified(who)
	_, err := srv.as(who, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Shell Co"})
	require.Equal(t, connect.CodePermissionDenied, code(err))
	require.Empty(t, deps.Partitions.Live, "no partition for an unverified person")
	deps.Emails.Verify(who, "me@example.com")
	_, err = srv.as(who, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Shell Co"})
	require.NoError(t, err)
}

// A create abandoned after tenancy made its partition (the process died
// before activation) is swept: the partition is removed, then the
// reservation; one that never got a partition is just dropped.
func (s *WorkspaceSuite) TestSweepAbandonedWorkspaces() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	repo := repository.NewWorkspaceRepository(deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName), TestRegistry)
	limits := repository.CreateLimits{PerOwnerPerDay: 10, OwnedMax: 10, GlobalPerDay: 1000, StaleAfter: time.Hour}
	withPart := &models.Workspace{Name: "Ghost A", NameKey: "ghost a", OwnerProfileID: "ghost-" + util.IDString()}
	_, err := repo.ReserveWorkspace(ctx, withPart, limits, time.Now())
	require.NoError(t, err)
	withPart.DataTenantID, withPart.DataPartitionID = "stawicv-tenant", "leaked-"+util.IDString()
	require.NoError(t, repo.RecordPartition(ctx, withPart))
	noPart := &models.Workspace{Name: "Ghost B", NameKey: "ghost b", OwnerProfileID: "ghost-" + util.IDString()}
	_, err = repo.ReserveWorkspace(ctx, noPart, limits, time.Now())
	require.NoError(t, err)
	fresh := &models.Workspace{Name: "Busy C", NameKey: "busy c", OwnerProfileID: "busy-" + util.IDString()}
	_, err = repo.ReserveWorkspace(ctx, fresh, limits, time.Now())
	require.NoError(t, err)

	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).Table(models.Workspace{}.TableName()).
		Where("id IN ?", []string{withPart.ID, noPart.ID}).Update("created_at", time.Now().Add(-time.Hour)).Error)

	n, err := deps.Svc.SweepAbandonedWorkspaces(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 2)
	require.Contains(t, deps.Partitions.Removed, withPart.DataPartitionID, "the leaked partition is removed")
	stale, err := repo.StaleReservations(ctx, time.Now().Add(-time.Minute), 100)
	require.NoError(t, err)
	for _, w := range stale {
		require.NotContains(t, []string{withPart.ID, noPart.ID}, w.ID)
	}
	var left int64
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).Model(&models.Workspace{}).Where("id = ?", fresh.ID).Count(&left).Error)
	require.EqualValues(t, 1, left, "a create still in progress is left alone")
}

// The invitation goes to the invitee's profile-service contact (looked up,
// or created, by email with the ATS's service credentials), never to the
// bare address service-notification ignores. The invite link is a
// credential: once the email is delivered, the stored outbox payload no
// longer holds it.
func (s *WorkspaceSuite) TestInvite_SentToTheInviteesContactAndLinkRedacted() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	ctx, deps := s.CreateServiceWithNotify(t, cli)
	profile := &FakeProfile{}
	owner := "red-" + util.IDString()
	ws, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), "Redact Co")
	require.NoError(t, err)
	bound := business.WithWorkspace(ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, owner), ws, models.RoleOwner)
	invitee := "new-" + strings.ToLower(util.IDString()) + "@example.com"
	res, err := deps.Svc.InviteMember(bound, invitee, models.RoleRecruiter)
	require.NoError(t, err)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	worker := &business.OutboxWorker{
		Outbox: deps.Outbox, Notify: cli, RetryBase: time.Millisecond,
		Contacts: business.ProfileContacts{Client: profile.Client(t, ATSServiceToken())},
	}
	go runOutboxLoop(runCtx, worker, 5*time.Millisecond)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var row models.OutboxMessage
	require.Eventually(t, func() bool {
		return pool.DB(repository.SystemScope(ctx, "test"), true).
			Where("kind = ? AND idempotency_key = ?", models.OutboxKindWorkspaceInvite, "workspace.invite:"+res.Invite.ID).
			First(&row).Error == nil && row.Status == models.OutboxSent
	}, 10*time.Second, 20*time.Millisecond)
	require.NotContains(t, row.PayloadJSON, "invite_url")
	require.NotContains(t, row.PayloadJSON, res.URL)
	require.Contains(t, row.PayloadJSON, invitee, "only the link is removed")

	contactID := profile.ContactID(invitee)
	require.NotEmpty(t, contactID, "the invitee's contact was looked up or created")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var delivered bool
	for _, n := range fake.got {
		if n.GetPayload().AsMap()["invite_url"] != res.URL {
			continue
		}
		delivered = true
		require.Equal(t, contactID, n.GetRecipient().GetContactId(), "sent to the invitee's contact")
		require.Empty(t, n.GetRecipient().GetDetail(), "never to a bare address")
		require.Empty(t, n.GetRecipient().GetProfileId(), "no profile is created for the invitee")
	}
	require.True(t, delivered, "the email carried the link")
	for _, tok := range profile.Tokens() {
		require.Equal(t, "Bearer "+ATSServiceToken(), tok)
	}
}

// An invite whose contact cannot be resolved is not sent, and not marked
// sent: it stays in the outbox, retried, until service-profile answers.
func (s *WorkspaceSuite) TestInvite_WaitsUntilTheContactResolves() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	ctx, deps := s.CreateServiceWithNotify(t, cli)
	profile := &FakeProfile{Fail: true}
	owner := "wait-" + util.IDString()
	ws, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), "Wait Co")
	require.NoError(t, err)
	bound := business.WithWorkspace(ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, owner), ws, models.RoleOwner)
	invitee := "wait-" + strings.ToLower(util.IDString()) + "@example.com"
	res, err := deps.Svc.InviteMember(bound, invitee, models.RoleRecruiter)
	require.NoError(t, err)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	read := func() models.OutboxMessage {
		var row models.OutboxMessage
		require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
			Where("kind = ? AND idempotency_key = ?", models.OutboxKindWorkspaceInvite, "workspace.invite:"+res.Invite.ID).
			First(&row).Error)
		return row
	}
	sentTo := func() int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		n := 0
		for _, got := range fake.got {
			if got.GetPayload().AsMap()["invite_url"] == res.URL {
				n++
			}
		}
		return n
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	worker := &business.OutboxWorker{
		// A retry base well above the poll keeps the row short of the
		// attempt limit while the test watches it.
		Outbox: deps.Outbox, Notify: cli, RetryBase: 50 * time.Millisecond,
		Contacts: business.ProfileContacts{Client: profile.Client(t, ATSServiceToken())},
	}
	go runOutboxLoop(runCtx, worker, 5*time.Millisecond)
	require.Eventually(t, func() bool { return read().Attempts >= 2 }, 10*time.Second, 10*time.Millisecond,
		"the failed lookup is retried")
	row := read()
	require.NotEqual(t, models.OutboxSent, row.Status, "never marked sent without a contact")
	require.NotEqual(t, models.OutboxFailed, row.Status, "still to be retried")
	require.Zero(t, sentTo(), "nothing reached service-notification")

	profile.SetFail(false)
	require.Eventually(t, func() bool { return read().Status == models.OutboxSent }, 10*time.Second, 10*time.Millisecond)
	require.Equal(t, 1, sentTo())
}

// An invite and its email intent are one write: if the email row cannot be
// stored, no invite exists (none stranded without its email).
func (s *WorkspaceSuite) TestInvite_StoredWithItsEmailOrNotAtAll() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	repo := repository.NewWorkspaceRepository(pool, TestRegistry)
	limits := repository.InviteLimits{PerWorkspaceDay: 100, PerInviterDay: 100}
	key := "workspace.invite:taken-" + util.IDString()
	taken := &models.OutboxMessage{Kind: models.OutboxKindWorkspaceInvite, PayloadJSON: "{}", Status: models.OutboxPending, IdempotencyKey: key}
	taken.TenantID, taken.PartitionID = TestRegistry.TenantID, TestRegistry.PartitionID
	require.NoError(t, deps.Outbox.CreateFor(ctx, taken))

	inv := &models.WorkspaceInvite{WorkspaceID: "ws-" + util.IDString(), Email: "a@example.com", Role: models.RoleRecruiter,
		TokenHash: util.IDString(), Status: models.InvitePending, ExpiresAt: time.Now().Add(time.Hour), InvitedBy: "own"}
	clash := &models.OutboxMessage{Kind: models.OutboxKindWorkspaceInvite, PayloadJSON: "{}", Status: models.OutboxPending, IdempotencyKey: key}
	require.Error(t, repo.CreateInvite(ctx, inv, clash, limits, time.Now()))
	var n int64
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).Model(&models.WorkspaceInvite{}).
		Where("workspace_id = ?", inv.WorkspaceID).Count(&n).Error)
	require.Zero(t, n, "the email row failed, so the invite was rolled back")
}

// A workspace invite that fails for good keeps no invite link: whether the
// last MarkFailed or the claim that finds its holder gone fails it.
func (s *WorkspaceSuite) TestInvite_LinkRedactedWhenDeliveryFailsForGood() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	db := func() *gorm.DB { return pool.DB(repository.SystemScope(ctx, "test"), false) }
	mk := func() *models.OutboxMessage {
		m := &models.OutboxMessage{Kind: models.OutboxKindWorkspaceInvite, Status: models.OutboxPending,
			PayloadJSON:    `{"email":"x@example.com","invite_url":"https://stawicv.test/ats/invite?token=secret"}`,
			IdempotencyKey: "workspace.invite:" + util.IDString()}
		m.TenantID, m.PartitionID = TestRegistry.TenantID, TestRegistry.PartitionID
		require.NoError(t, deps.Outbox.CreateFor(ctx, m))
		return m
	}
	read := func(id string) models.OutboxMessage {
		var row models.OutboxMessage
		require.NoError(t, db().Where("id = ?", id).First(&row).Error)
		return row
	}
	sys := repository.SystemScope(ctx, "test")
	// The suites share the outbox: other tests leave invites pending (one
	// whose contact never resolved is retried), so claim them all.
	const claimAll = 200

	// 1. The last attempt's MarkFailed.
	a := mk()
	require.NoError(t, db().Table(models.OutboxMessage{}.TableName()).Where("id = ?", a.ID).Update("attempts", 7).Error)
	var held *models.OutboxMessage
	for i := 0; i < 50 && held == nil; i++ {
		claimed, err := deps.Outbox.Claim(sys, claimAll, time.Minute)
		require.NoError(t, err)
		for _, c := range claimed {
			if c.ID == a.ID {
				held = c
			}
		}
	}
	require.NotNil(t, held, "row %+v", read(a.ID))
	require.NoError(t, deps.Outbox.MarkFailed(sys, held.ID, held.ClaimToken, time.Millisecond))
	row := read(a.ID)
	require.Equal(t, models.OutboxFailed, row.Status)
	require.NotContains(t, row.PayloadJSON, "invite_url")
	require.Contains(t, row.PayloadJSON, "x@example.com")

	// 2. A holder that died after the last attempt: the next claim fails it.
	b := mk()
	require.NoError(t, db().Table(models.OutboxMessage{}.TableName()).Where("id = ?", b.ID).
		Updates(map[string]any{"status": models.OutboxSending, "attempts": 8, "claim_token": "dead",
			"lease_until": time.Now().Add(-time.Minute)}).Error)
	_, err := deps.Outbox.Claim(sys, claimAll, time.Minute)
	require.NoError(t, err)
	row = read(b.ID)
	require.Equal(t, models.OutboxFailed, row.Status)
	require.NotContains(t, row.PayloadJSON, "invite_url")

	// A retryable failure keeps the link (the email is still to be sent).
	c := mk()
	claimed, err := deps.Outbox.Claim(sys, claimAll, time.Minute)
	require.NoError(t, err)
	for _, m := range claimed {
		if m.ID == c.ID {
			require.NoError(t, deps.Outbox.MarkFailed(sys, m.ID, m.ClaimToken, time.Millisecond))
		}
	}
	require.Contains(t, read(c.ID).PayloadJSON, "invite_url")
}

// Production regression: a new employer signed in by email OTP (profile
// homed in the platform root, app token without the profile audience) can
// create a workspace, and an invitee can accept, with the verified-email
// check reading their own profile with the ATS's service credentials.
func (s *WorkspaceSuite) TestOwnProfileEmails_CreateAndAccept() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	owner, mate, other := "own-"+util.IDString(), "mate-"+util.IDString(), "oth-"+util.IDString()
	phoneUser := "ph-" + util.IDString()
	contact := func(id, detail string) *profilev1.ProfileObject {
		typ := profilev1.ContactType_EMAIL
		if strings.HasPrefix(detail, "+") {
			typ = profilev1.ContactType_MSISDN
		}
		return &profilev1.ProfileObject{Contacts: []*profilev1.ContactObject{{Id: id, Type: typ, Detail: detail}}}
	}
	fake := &FakeProfile{Profiles: map[string]*profilev1.ProfileObject{
		owner:     contact("c-owner", "Owner@Example.com"),
		mate:      contact("c-mate", "mate@example.com"),
		other:     contact("c-other", "other@example.com"),
		phoneUser: contact("c-phone", "+254700000000"),
	}}
	for id, p := range fake.Profiles {
		p.Id = id
	}
	deps.Svc.Emails = business.ProfileEmails{Client: fake.Client(t, ATSServiceToken())}

	// Each person signs in with the Stawi CV app token: no profile audience.
	as := func(profile, contactID string) context.Context {
		c := &security.AuthenticationClaims{TenantID: "stawicv-tenant", PartitionID: "stawicv-partition", ContactID: contactID}
		c.Subject = profile
		return security.JwtToContext(c.ClaimsToContext(ctx), AppToken(profile))
	}
	ws, created, err := deps.Svc.CreateWorkspace(as(owner, "c-owner"), "Root Homed Ltd")
	require.NoError(t, err, "the sign-in email is verified: the workspace is created")
	require.True(t, created)

	bound := business.WithWorkspace(ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, owner), ws, models.RoleOwner)
	res, err := deps.Svc.InviteMember(bound, "mate@example.com", models.RoleRecruiter)
	require.NoError(t, err)
	u, err := url.Parse(res.URL)
	require.NoError(t, err)
	token := u.Query().Get("token")

	_, _, err = deps.Svc.AcceptInvite(as(other, "c-other"), token)
	require.ErrorIs(t, err, models.ErrForbidden, "another person's verified email does not match")
	got, role, err := deps.Svc.AcceptInvite(as(mate, "c-mate"), token)
	require.NoError(t, err, "the invitee's sign-in email matches the invite")
	require.Equal(t, ws.ID, got.ID)
	require.Equal(t, models.RoleRecruiter, role)

	// A phone-code sign-in proves a real person: it may create a workspace,
	// but cannot accept an email invite.
	_, created, err = deps.Svc.CreateWorkspace(as(phoneUser, "c-phone"), "Phone Signed Ltd")
	require.NoError(t, err, "a verified phone sign-in may create a workspace")
	require.True(t, created)
	res2, err := deps.Svc.InviteMember(bound, "phone-user@example.com", models.RoleInterviewer)
	require.NoError(t, err)
	u2, err := url.Parse(res2.URL)
	require.NoError(t, err)
	_, _, err = deps.Svc.AcceptInvite(as(phoneUser, "c-phone"), u2.Query().Get("token"))
	require.ErrorIs(t, err, models.ErrForbidden, "an invite needs the invited email")
	require.Contains(t, err.Error(), "sign in with the email the invite was sent to")

	// A profile service-profile cannot find: an error, never "no verified email".
	_, _, err = deps.Svc.CreateWorkspace(as("x-"+util.IDString(), "c-x"), "Unknown Ltd")
	require.ErrorIs(t, err, models.ErrUnavailable)

	for _, a := range fake.Auth {
		require.Equal(t, "Bearer "+ATSServiceToken(), a, "every read carries the ATS's service token")
	}
}

// TestCompanyProfile_CreateUpdateAndRefreshListings covers the company
// profile end to end: one institution profile per company workspace, reused
// by jobs, surfaced on listing events, and refreshed when the brand changes.
func (s *WorkspaceSuite) TestCompanyProfile_CreateUpdateAndRefreshListings() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner := "own-" + util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Acme Dairies"})
	require.NoError(t, err)
	require.Equal(t, 1, deps.Companies.next, "the workspace creation created its company profile")
	wsID := ws.GetWorkspace().GetId()
	own := srv.as(owner, wsID)

	initial, err := own.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.Equal(t, "Acme Dairies", initial.GetCompany().GetName())
	require.NotEmpty(t, initial.GetCompany().GetProfileId())
	require.Empty(t, initial.GetCompany().GetLogoUrl())

	updated, err := own.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairies", LogoUrl: "https://cdn.acme.test/logo.png",
		Description: "A farmer-owned dairy co-operative.", Website: "acme.test",
		Industry: "Dairy", Country: "Kenya", City: "Nakuru",
	})
	require.NoError(t, err)
	require.Equal(t, initial.GetCompany().GetProfileId(), updated.GetCompany().GetProfileId(),
		"the workspace's existing profile is reused, never recreated")
	storedLogo := updated.GetCompany().GetLogoUrl()
	require.True(t, strings.HasPrefix(storedLogo, "https://files.test/files/v1/public/media/service_file/logo-"), storedLogo)
	require.Equal(t, []string{"https://cdn.acme.test/logo.png"}, deps.Logos.Fetched,
		"an external logo URL is fetched and uploaded once")
	require.Len(t, deps.Logos.Stored, 1)
	require.Equal(t, "image/png", deps.Logos.Stored[0].ContentType)
	require.Equal(t, "https://acme.test", updated.GetCompany().GetWebsite())
	require.Equal(t, "KE", updated.GetCompany().GetCountry())
	require.Equal(t, "Nakuru", updated.GetCompany().GetCity())

	// A company job takes its employer from the workspace/company profile,
	// never from free text supplied on the job.
	job, err := own.CreateJob(ctx, &atsv1.CreateJobRequest{
		Title: "Dairy hand", Description: "Milking and records", Location: "Nakuru", EmployerName: "Spoofed Co",
	})
	require.NoError(t, err)
	require.Equal(t, "Acme Dairies", job.GetJob().GetEmployerName())
	jobID := job.GetJob().GetId()
	_, err = own.PublishJob(ctx, &atsv1.PublishJobRequest{Id: jobID})
	require.NoError(t, err)

	events := listingEvents(t, ctx, deps, jobID)
	require.Len(t, events, 1)
	require.Equal(t, "Acme Dairies", events[0].EmployerName)
	require.NotNil(t, events[0].Company)
	require.Equal(t, initial.GetCompany().GetProfileId(), events[0].Company.ProfileID)
	require.Equal(t, storedLogo, events[0].Company.LogoURL)
	require.Equal(t, "A farmer-owned dairy co-operative.", events[0].Company.Description)
	require.Equal(t, "https://acme.test", events[0].Company.Website)
	require.Equal(t, "Dairy", events[0].Company.Industry)
	require.Equal(t, "KE", events[0].Company.Country)
	require.Equal(t, "Nakuru", events[0].Company.City)

	// A rename and new logo propagate to the workspace, its jobs and its
	// listed public state (a new listing revision carrying the new brand).
	renamed, err := own.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairy Co-op", LogoUrl: "https://cdn.acme.test/logo-2.png",
		Description: "A farmer-owned dairy co-operative.", Website: "https://acme.test/",
		Industry: "Dairy", Country: "KE", City: "Nakuru",
	})
	require.NoError(t, err)
	require.Equal(t, "Acme Dairy Co-op", renamed.GetCompany().GetName())
	storedLogo2 := renamed.GetCompany().GetLogoUrl()
	require.NotEqual(t, storedLogo, storedLogo2)
	require.Equal(t, []string{"https://cdn.acme.test/logo.png", "https://cdn.acme.test/logo-2.png"}, deps.Logos.Fetched)

	read, err := own.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.Equal(t, "Acme Dairy Co-op", read.GetCompany().GetName())
	require.Equal(t, storedLogo2, read.GetCompany().GetLogoUrl())

	jobs, err := own.ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.NoError(t, err)
	require.Len(t, jobs.GetJobs(), 1)
	require.Equal(t, "Acme Dairy Co-op", jobs.GetJobs()[0].GetEmployerName())

	events = listingEvents(t, ctx, deps, jobID)
	require.Len(t, events, 2)
	require.Equal(t, int64(2), events[1].Revision)
	require.Equal(t, "Acme Dairy Co-op", events[1].EmployerName)
	require.Equal(t, storedLogo2, events[1].Company.LogoURL)

	// Outsiders cannot read or change the company profile.
	outsider := "out-" + util.IDString()
	_, err = srv.as(outsider, wsID).GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err))

	// A logo already stored in public files media is not fetched again.
	_, err = own.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairy Co-op", LogoUrl: storedLogo2, Description: "A farmer-owned dairy co-operative.",
		Website: "https://acme.test/", Industry: "Dairy", Country: "KE", City: "Nakuru",
	})
	require.NoError(t, err)
	require.Len(t, deps.Logos.Fetched, 2, "stored public logo URL is reused, not downloaded again")

	// Invalid details are refused without changing the stored profile.
	_, err = own.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairy Co-op", LogoUrl: "ftp://cdn.acme.test/logo.png",
	})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = own.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairy Co-op", Country: "Atlantis",
	})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
}

func listingEvents(t *testing.T, ctx context.Context, deps *Deps, jobID string) []eventsv1.EmployerListingV1 {
	t.Helper()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND idempotency_key LIKE ?", models.OutboxKindListing, "listing:"+jobID+":%").
		Order("created_at, id").Find(&rows).Error)
	out := make([]eventsv1.EmployerListingV1, 0, len(rows))
	for _, r := range rows {
		var ev eventsv1.EmployerListingV1
		require.NoError(t, json.Unmarshal([]byte(r.PayloadJSON), &ev))
		out = append(out, ev)
	}
	return out
}

// TestCompanyProfile_UploadLogo covers direct file uploads (validated bytes,
// stored as public media) and rejects unsupported or oversized files.
func (s *WorkspaceSuite) TestCompanyProfile_UploadLogo() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner := "own-" + util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Logo Co"})
	require.NoError(t, err)
	own := srv.as(owner, ws.GetWorkspace().GetId())

	logo := fakeLogoPNG()
	uploaded, err := own.UploadCompanyLogo(ctx, &atsv1.UploadCompanyLogoRequest{
		Data: logo, Filename: "brand.png", ContentType: "image/png",
	})
	require.NoError(t, err)
	url := uploaded.GetCompany().GetLogoUrl()
	require.True(t, strings.HasPrefix(url, "https://files.test/files/v1/public/media/service_file/logo-"), url)
	require.Len(t, deps.Logos.Stored, 1)
	require.Equal(t, "image/png", deps.Logos.Stored[0].ContentType)
	require.Equal(t, "company-logo.png", deps.Logos.Stored[0].Filename)
	require.Equal(t, logo, deps.Logos.Stored[0].Data, "uploaded bytes are stored unchanged")

	read, err := own.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.Equal(t, url, read.GetCompany().GetLogoUrl())

	// Unsupported bytes and files over 512 KiB are refused.
	_, err = own.UploadCompanyLogo(ctx, &atsv1.UploadCompanyLogoRequest{Data: []byte("<svg></svg>"), Filename: "logo.svg"})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = own.UploadCompanyLogo(ctx, &atsv1.UploadCompanyLogoRequest{
		Data: bytes.Repeat([]byte{0x89, 'P', 'N', 'G'}, (512<<10)/4+1), Filename: "huge.png",
	})
	require.Equal(t, connect.CodeInvalidArgument, code(err))
	require.Contains(t, err.Error(), "512 KB")
	require.Len(t, deps.Logos.Stored, 1, "rejected uploads store nothing")
}

func (s *WorkspaceSuite) TestInternalHires_ListsOnlyOwnedHiredCandidates() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	alice, bob := "alice-"+util.IDString(), "bob-"+util.IDString()
	hire := func(owner, name, candidate string) (string, string) {
		ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: name})
		require.NoError(t, err)
		cli := srv.as(owner, ws.GetWorkspace().GetId())
		job, err := cli.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Supervisor " + name})
		require.NoError(t, err)
		app, err := cli.CreateApplication(ctx, &atsv1.CreateApplicationRequest{
			JobId: job.GetJob().GetId(), ProfileId: candidate,
		})
		require.NoError(t, err)
		for _, stage := range []string{models.StageScreen, models.StageInterview} {
			_, err = cli.AdvanceApplication(ctx, &atsv1.AdvanceApplicationRequest{
				Id: app.GetApplication().GetId(), ToStage: stage,
			})
			require.NoError(t, err)
		}
		_, err = cli.HireApplication(ctx, &atsv1.HireApplicationRequest{Id: app.GetApplication().GetId()})
		require.NoError(t, err)
		return ws.GetWorkspace().GetId(), job.GetJob().GetId()
	}
	aliceWS, aliceJob := hire(alice, "Alice Co", "cand-alice")
	hire(bob, "Bob Co", "cand-bob")

	rows, err := deps.Svc.HiresForOwner(ctx, alice)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, aliceWS, rows[0].WorkspaceID)
	require.Equal(t, "Alice Co", rows[0].WorkspaceName)
	require.Equal(t, "cand-alice", rows[0].ProfileID)
	require.Equal(t, aliceJob, rows[0].JobID)
	require.Equal(t, "Supervisor Alice Co", rows[0].JobTitle)

	// The internal handler returns the same rows and validates profile_id.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_internal/hires?profile_id="+alice, nil)
	handlers.InternalHiresHandler{Service: deps.Svc}.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Hires []models.HiredCandidateDTO `json:"hires"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Hires, 1)
	require.Equal(t, aliceWS, body.Hires[0].WorkspaceID)

	rec = httptest.NewRecorder()
	handlers.InternalHiresHandler{Service: deps.Svc}.ServeHTTP(
		rec, httptest.NewRequest(http.MethodGet, "/_internal/hires", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
