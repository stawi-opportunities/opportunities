package tests

import (
	"fmt"
	"net/url"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// Concurrent deliveries of one message create one draft and one link reply,
// and the per-sender help cap holds under concurrent replies.
func (s *PostSuite) TestIntake_ConcurrentDuplicateAndHelpCap() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	phone := newPhone()
	msgID := util.IDString()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- deps.Svc.HandleInbound(ctx, business.InboundMessage{
				ID: msgID, From: phone, Channel: "sms", Text: swahiliPost,
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	db := pool.DB(repository.SystemScope(ctx, "test"), true)
	var drafts, links int64
	require.NoError(t, db.Model(&models.PostDraft{}).Where("source_message_id = ?", msgID).Count(&drafts).Error)
	require.NoError(t, db.Model(&models.OutboxMessage{}).Where("idempotency_key = ?", "intake-link:"+msgID).Count(&links).Error)
	require.EqualValues(t, 1, drafts, "one draft per source message")
	require.EqualValues(t, 1, links, "one reply per source message")

	helpPhone := newPhone()
	var helpWG sync.WaitGroup
	helpErrs := make(chan error, 8)
	for i := range 8 {
		helpWG.Add(1)
		go func(i int) {
			defer helpWG.Done()
			helpErrs <- deps.Svc.HandleInbound(ctx, business.InboundMessage{
				ID: fmt.Sprintf("help-%d-%s", i, util.IDString()), From: helpPhone,
				Channel: "sms", Text: "KAZI: Mpishi\nMJI: Nakuru",
			})
		}(i)
	}
	helpWG.Wait()
	close(helpErrs)
	for err := range helpErrs {
		require.NoError(t, err)
	}
	var helps int64
	require.NoError(t, db.Model(&models.OutboxMessage{}).
		Where("kind = ? AND idempotency_key LIKE 'intake-help:%'", models.OutboxKindPostIntakeReply).
		Count(&helps).Error)
	require.EqualValues(t, 3, helps, "per-phone help reply cap holds under concurrency")
}

// Two owners removing each other concurrently cannot leave the workspace
// ownerless: member mutations serialise on the workspace guard.
func (s *WorkspaceSuite) TestWorkspace_ConcurrentOwnerRemovalKeepsAnOwner() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner, mate := "own-"+util.IDString(), "mate-"+util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Owners Co"})
	require.NoError(t, err)
	wsID := ws.GetWorkspace().GetId()
	own := srv.as(owner, wsID)
	inv, err := own.InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "mate@example.com", Role: "recruiter"})
	require.NoError(t, err)
	token := inviteToken(t, inv.GetInviteUrl())
	deps.Emails.Verify(mate, "mate@example.com")
	_, err = srv.as(mate, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: token})
	require.NoError(t, err)
	_, err = own.ChangeMemberRole(ctx, &atsv1.ChangeMemberRoleRequest{ProfileId: mate, Role: "owner"})
	require.NoError(t, err)
	mateSrv := srv.as(mate, wsID)

	var wg sync.WaitGroup
	results := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := own.RemoveMember(ctx, &atsv1.RemoveMemberRequest{ProfileId: mate})
		results <- err
	}()
	go func() {
		defer wg.Done()
		_, err := mateSrv.RemoveMember(ctx, &atsv1.RemoveMemberRequest{ProfileId: owner})
		results <- err
	}()
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	require.Equal(t, 1, successes, "exactly one owner removal can win")

	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var owners, members int64
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Model(&models.WorkspaceMember{}).
		Where("workspace_id = ?", wsID).Count(&members).Error)
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Model(&models.WorkspaceMember{}).
		Where("workspace_id = ? AND role = ?", wsID, models.RoleOwner).Count(&owners).Error)
	require.EqualValues(t, 1, members)
	require.EqualValues(t, 1, owners, "a workspace must keep an owner")
}

// Concurrent accepts of one invite token admit one member once.
func (s *WorkspaceSuite) TestWorkspace_ConcurrentAcceptInviteOnce() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner, mate := "own-"+util.IDString(), "mate-"+util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Invite Race Co"})
	require.NoError(t, err)
	wsID := ws.GetWorkspace().GetId()
	inv, err := srv.as(owner, wsID).InviteMember(ctx, &atsv1.InviteMemberRequest{Email: "race@example.com", Role: "recruiter"})
	require.NoError(t, err)
	token := inviteToken(t, inv.GetInviteUrl())
	deps.Emails.Verify(mate, "race@example.com")

	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := srv.as(mate, "").AcceptInvite(ctx, &atsv1.AcceptInviteRequest{Token: token})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	ok := 0
	for err := range errs {
		if err == nil {
			ok++
			continue
		}
		require.Equal(t, connect.CodeNotFound, code(err), "a used invite is not found: %v", err)
	}
	require.Equal(t, 1, ok, "the invite is accepted once")
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var members int64
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Model(&models.WorkspaceMember{}).
		Where("workspace_id = ? AND profile_id = ?", wsID, mate).Count(&members).Error)
	require.EqualValues(t, 1, members)
}

func inviteToken(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	require.NoError(t, err)
	tok := u.Query().Get("token")
	require.NotEmpty(t, tok)
	return tok
}
