package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// undoHookPosts is the real post repository with a hook run before each
// refund undo (a Save that withdraws a spent credit): an error from the
// hook is returned instead of saving.
type undoHookPosts struct {
	repository.PostRepository
	mu    sync.Mutex
	undos int
	hook  func(n int, pj repository.PostedJob) error
}

func (p *undoHookPosts) Save(ctx context.Context, pj repository.PostedJob, jobFields, postFields []string, msg *models.OutboxMessage, reopenLimit int64, use *repository.CreditUse) error {
	if use != nil && use.Revoke != "" {
		p.mu.Lock()
		p.undos++
		n := p.undos
		p.mu.Unlock()
		if err := p.hook(n, pj); err != nil {
			return err
		}
	}
	return p.PostRepository.Save(ctx, pj, jobFields, postFields, msg, reopenLimit, use)
}

// sysDB is the test database as the service's system principal.
func (s *PostSuite) sysDB(ctx context.Context, deps *Deps) *gorm.DB {
	return deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).
		DB(repository.SystemScope(ctx, "test"), false)
}

// postStatus is the status of the caller's post id.
func (s *PostSuite) postStatus(ctx context.Context, me atsv1connect.AtsServiceClient, id string) string {
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(s.T(), err)
	return got.GetPost().GetStatus()
}

// forceRefund records a refund of paymentID with force.
func (s *PostSuite) forceRefund(ctx context.Context, deps *Deps, paymentID string) int {
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader([]byte(`{"payment_id":"`+paymentID+`","force":true}`)))
	httpmw.RequireAdmin(httpmw.AdminAuthConfig{AllowUnauthenticated: true}, handlers.PostRefundHandler(deps.Svc)).ServeHTTP(rec, req)
	return rec.Code
}

// packWithTwoPosts is a poster who used their free post, bought a pack of
// five 14-day posts and put two posts up with it.
func (s *PostSuite) packWithTwoPosts(ctx context.Context, deps *Deps, srv hireServer) (me atsv1connect.AtsServiceClient, prompt string, posts []string) {
	t := s.T()
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me = srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	pack, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5"})
	require.NoError(t, err)
	prompt = pack.GetPayment().GetPaymentId()
	s.pay(ctx, deps, srv, poster, prompt)
	for range 2 {
		p, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
		require.NoError(t, err)
		require.Equal(t, "open", p.GetPost().GetStatus())
		posts = append(posts, p.GetPost().GetId())
	}
	return me, prompt, posts
}

// A refund that fails part way (the second post's undo errors) is not
// marked applied; the next refund sweep completes it, and nothing is
// undone twice.
func (s *PostSuite) TestPaidPost_RefundFailedPartWayIsCompletedBySweep() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 10, OpenPerPoster: 10, GlobalPerDay: 1000, WaitingPerPoster: 5}
	me, prompt, posts := s.packWithTwoPosts(ctx, deps, srv)

	real := deps.Svc.Posts
	hooked := &undoHookPosts{PostRepository: real, hook: func(n int, _ repository.PostedJob) error {
		if n == 2 {
			return errors.New("injected: database unavailable")
		}
		return nil
	}}
	deps.Svc.Posts = hooked
	code0, _ := s.adminRefund(ctx, deps, prompt)
	require.Equal(t, http.StatusBadGateway, code0)
	require.Equal(t, "refunded", s.postStatus(ctx, me, posts[0]))
	require.Equal(t, "open", s.postStatus(ctx, me, posts[1]), "its undo failed")
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
	require.NoError(t, err)
	require.Equal(t, billing.StatusRefunded, row.Status, "no activation may run after the refund is recorded")
	require.Nil(t, row.RefundAppliedAt, "not every step succeeded")
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, cfg.GetCredits(), "unused credits are withdrawn before the spent ones")

	// The next sweep (no provider refund state needed) completes it.
	n, err := deps.Svc.SweepPostRefunds(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, "refunded", s.postStatus(ctx, me, posts[1]))
	require.Equal(t, 3, hooked.undos, "the first post's undo is not run again")
	row, err = deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
	require.NoError(t, err)
	require.NotNil(t, row.RefundAppliedAt)
	ls := s.listing(ctx, deps, posts[1])
	require.False(t, ls[len(ls)-1].Listed, "off the board")

	n, err = deps.Svc.SweepPostRefunds(ctx, 100)
	require.NoError(t, err)
	require.Zero(t, n, "an applied refund is done")
	code0, out := s.adminRefund(ctx, deps, prompt)
	require.Equal(t, http.StatusOK, code0, "recording it again is harmless")
	require.Empty(t, out["posts_taken_down"])
}

// A post changed by another writer while its credit is undone (the expiry
// sweep, a poster edit) is reread and the undo reapplied in the same call.
func (s *PostSuite) TestPaidPost_RefundRetriesAConcurrentPostChange() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 10, OpenPerPoster: 10, GlobalPerDay: 1000, WaitingPerPoster: 5}
	me, prompt, posts := s.packWithTwoPosts(ctx, deps, srv)

	db := s.sysDB(ctx, deps)
	conflicted := map[string]bool{}
	hooked := &undoHookPosts{PostRepository: deps.Svc.Posts, hook: func(_ int, pj repository.PostedJob) error {
		if !conflicted[pj.Post.JobID] {
			// Another writer saves each post first: its version moves on.
			conflicted[pj.Post.JobID] = true
			return db.Exec("UPDATE ats_posts SET version = version + 1 WHERE job_id = ?", pj.Post.JobID).Error
		}
		return nil
	}}
	deps.Svc.Posts = hooked
	code0, out := s.adminRefund(ctx, deps, prompt)
	require.Equal(t, http.StatusOK, code0)
	require.ElementsMatch(t, []any{posts[0], posts[1]}, out["posts_taken_down"])
	require.Len(t, conflicted, 2, "each post's undo met a conflict")
	require.Equal(t, 4, hooked.undos, "each undo retried once")
	for _, id := range posts {
		require.Equal(t, "refunded", s.postStatus(ctx, me, id))
	}
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
	require.NoError(t, err)
	require.NotNil(t, row.RefundAppliedAt)
}

// Refunding a payment touches only the run of the post it paid for: once
// the post expired and went back up on another payment, the refunded
// payment's credit is withdrawn and the later run is left alone.
func (s *PostSuite) TestPaidPost_RefundLeavesALaterRunAlone() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 10, OpenPerPoster: 10, GlobalPerDay: 1000, WaitingPerPoster: 5}
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")

	expireAndReopen := func(id string) (string, time.Time) {
		s.setExpiry(ctx, deps, id, time.Now().Add(-time.Minute))
		_, err := deps.Svc.ExpirePosts(ctx, 500)
		require.NoError(t, err)
		require.Equal(t, "expired", s.postStatus(ctx, me, id))
		back, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 14})
		require.NoError(t, err)
		s.pay(ctx, deps, srv, poster, back.GetPayment().GetPaymentId())
		got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
		require.NoError(t, err)
		require.Equal(t, "open", got.GetPost().GetStatus())
		return back.GetPayment().GetPaymentId(), expiresAt(t, got.GetPost())
	}

	// An extension of the first run, refunded during the second run.
	free, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	id := free.GetPost().GetId()
	ext, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 14})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, ext.GetPayment().GetPaymentId())
	reopenPrompt, end := expireAndReopen(id)
	code0, out := s.adminRefund(ctx, deps, ext.GetPayment().GetPaymentId())
	require.Equal(t, http.StatusOK, code0)
	require.Empty(t, out["posts_taken_down"])
	require.Empty(t, out["posts_shortened"], "the later run keeps its days")
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())
	require.Equal(t, end, expiresAt(t, got.GetPost()))

	// The payment that put a post up, refunded after it went back up.
	paid, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, paid.GetPayment().GetPaymentId())
	_, end2 := expireAndReopen(paid.GetPost().GetId())
	code0, out = s.adminRefund(ctx, deps, paid.GetPayment().GetPaymentId())
	require.Equal(t, http.StatusOK, code0)
	require.Empty(t, out["posts_taken_down"], "the later run was paid separately")
	got, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: paid.GetPost().GetId()})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())
	require.Equal(t, end2, expiresAt(t, got.GetPost()))

	// Refunding the payment of the current run still takes it down.
	code0, out = s.adminRefund(ctx, deps, reopenPrompt)
	require.Equal(t, http.StatusOK, code0)
	require.Equal(t, []any{id}, out["posts_taken_down"])
}

// A forced refund is refused while an activation holds a live claim on the
// checkout (it may be granting now), and allowed once the claim is gone.
func (s *PostSuite) TestPaidPost_ForceRefundWaitsForALiveActivation() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	bought, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5"})
	require.NoError(t, err)
	prompt := bought.GetPayment().GetPaymentId()
	lctx := repository.SystemScope(ctx, "test")
	_, _, err = deps.Ledger.ResolveStatus(lctx, prompt, billing.StatusPaid, "", "")
	require.NoError(t, err)
	claim, ok, err := deps.Ledger.ClaimActivation(lctx, prompt)
	require.NoError(t, err)
	require.True(t, ok)

	require.Equal(t, http.StatusConflict, s.forceRefund(ctx, deps, prompt), "an activation is running")
	row, err := deps.Ledger.GetByPromptID(lctx, prompt)
	require.NoError(t, err)
	require.Equal(t, billing.StatusPaid, row.Status)

	// Its lease runs out (a crashed activator): the refund may be recorded.
	require.NoError(t, s.sysDB(ctx, deps).Exec("UPDATE candidate_checkouts SET activation_claimed_at = ? WHERE prompt_id = ?",
		claim.At.Add(-billing.ActivationLease-time.Minute), prompt).Error)
	require.Equal(t, http.StatusOK, s.forceRefund(ctx, deps, prompt))
	_, ok, err = deps.Ledger.ClaimActivation(lctx, prompt)
	require.NoError(t, err)
	require.False(t, ok, "no activation after the refund")
}

// A spent credit with no recorded effect is an error, not guessed: the
// refund is not marked applied.
func (s *PostSuite) TestPaidPost_RefundOfCreditWithoutEffectFails() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 10, OpenPerPoster: 10, GlobalPerDay: 1000, WaitingPerPoster: 5}
	me, prompt, posts := s.packWithTwoPosts(ctx, deps, srv)
	require.NoError(t, s.sysDB(ctx, deps).Exec("UPDATE ats_post_credits SET effect = '' WHERE prompt_id = ? AND post_id = ?", prompt, posts[0]).Error)

	code0, _ := s.adminRefund(ctx, deps, prompt)
	require.Equal(t, http.StatusBadGateway, code0)
	require.Equal(t, "open", s.postStatus(ctx, me, posts[0]), "nothing guessed")
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
	require.NoError(t, err)
	require.Nil(t, row.RefundAppliedAt)
	// Settle it so later sweeps in the suite do not keep retrying it.
	require.NoError(t, s.sysDB(ctx, deps).Exec("UPDATE ats_post_credits SET effect = ? WHERE prompt_id = ? AND post_id = ?", models.CreditPutUp, prompt, posts[0]).Error)
	code0, _ = s.adminRefund(ctx, deps, prompt)
	require.Equal(t, http.StatusOK, code0)
}

// A partial refund is reported to operators once per amount, not every
// sweep.
func (s *PostSuite) TestPaidPost_PartialRefundNotedOnce() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	pack, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5"})
	require.NoError(t, err)
	prompt := pack.GetPayment().GetPaymentId()
	s.pay(ctx, deps, srv, poster, prompt)
	deps.Checkout.Refund(prompt, billing.RefundPartial)

	lctx := repository.SystemScope(ctx, "test")
	for range 2 {
		_, err := deps.Svc.SweepPostRefunds(ctx, 100)
		require.NoError(t, err)
	}
	var seen string
	require.NoError(t, s.sysDB(ctx, deps).Raw("SELECT partial_refund_seen FROM candidate_checkouts WHERE prompt_id = ?", prompt).Scan(&seen).Error)
	require.Equal(t, "USD", seen, "recorded on the first sweep")
	first, err := deps.Ledger.NotePartialRefund(lctx, prompt, "USD")
	require.NoError(t, err)
	require.False(t, first, "the same amount is not reported again")
	first, err = deps.Ledger.NotePartialRefund(lctx, prompt, "5.00 USD")
	require.NoError(t, err)
	require.True(t, first, "a new amount is")
	row, err := deps.Ledger.GetByPromptID(lctx, prompt)
	require.NoError(t, err)
	require.Equal(t, billing.StatusPaid, row.Status, "a partial refund withdraws nothing by itself")
}

// A post awaiting payment is purged a week after its latest checkout was
// opened, not a week after it was made.
func (s *PostSuite) TestPaidPost_UnpaidPurgeCountsFromTheLatestCheckout() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	w, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	id := w.GetPost().GetId()
	db := s.sysDB(ctx, deps)
	old := time.Now().AddDate(0, 0, -8)
	require.NoError(t, db.Exec("UPDATE ats_posts SET created_at = ?, pending_since = ? WHERE job_id = ?", old, old, id).Error)

	// The poster comes back and opens a new checkout for it.
	again, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 30})
	require.NoError(t, err)
	require.NotNil(t, again.GetPayment())
	_, err = deps.Svc.PurgeUnpaidPosts(ctx, 500)
	require.NoError(t, err)
	require.Equal(t, "awaiting_payment", s.postStatus(ctx, me, id), "its checkout is a minute old")

	require.NoError(t, db.Exec("UPDATE ats_posts SET pending_since = ? WHERE job_id = ?", old, id).Error)
	_, err = deps.Svc.PurgeUnpaidPosts(ctx, 500)
	require.NoError(t, err)
	_, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.Error(t, err, "abandoned a week after its latest checkout")
}

// An unpaid post that became the free post no longer waits on its
// checkout: paying that checkout later grants a credit kept for later.
func (s *PostSuite) TestPaidPost_FreeConversionReleasesTheCheckout() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	w, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	ren, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: w.GetPost().GetId(), DurationDays: 7})
	require.NoError(t, err)
	require.True(t, ren.GetPost().GetFree())
	require.Empty(t, ren.GetPost().GetPendingPaymentId())
	end := expiresAt(t, ren.GetPost())

	s.pay(ctx, deps, srv, poster, w.GetPayment().GetPaymentId())
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: w.GetPost().GetId()})
	require.NoError(t, err)
	require.Equal(t, end, expiresAt(t, got.GetPost()), "the free post is not extended by the old checkout")
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 30, Count: 1}}, protoCredits(cfg))
}

// A credit bought by the checkout a waiting post is paying with is that
// post's: another post of the same length does not take it.
func (s *PostSuite) TestPaidPost_WaitingPostKeepsItsCredit() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	w, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	prompt := w.GetPayment().GetPaymentId()

	// Its payment's credit is granted, not yet spent on it (the
	// fulfilment is between its two steps).
	var post models.Post
	require.NoError(t, s.sysDB(ctx, deps).Where("job_id = ?", w.GetPost().GetId()).First(&post).Error)
	part := repository.Partition{TenantID: post.TenantID, PartitionID: post.PartitionID}
	require.NoError(t, deps.Svc.Posts.GrantCredits(ctx, part, []*models.PostCredit{{
		PosterProfileID: poster, PromptID: prompt, ProductID: "post_30d", Days: 30,
	}}))
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, protoCredits(cfg), "reserved for the waiting post")

	other, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	require.NotNil(t, other.GetPayment(), "the other post pays for itself")
	require.Equal(t, "awaiting_payment", other.GetPost().GetStatus())

	s.pay(ctx, deps, srv, poster, prompt)
	require.Equal(t, "open", s.postStatus(ctx, me, w.GetPost().GetId()), "its own payment put it up")
}

// Posts whose reminder fails are skipped, and the sweep reads on past
// them: they never starve the posts after them.
func (s *PostSuite) TestPaidPost_FailingRemindersDoNotStarveLaterPosts() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 10, OpenPerPoster: 10, GlobalPerDay: 1000, WaitingPerPoster: 5}
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	s.buyCredits(ctx, deps, srv, poster, "post_14d_x5")
	var ids []string
	for i := range 3 {
		p, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
		require.NoError(t, err, "post %d", i)
		ids = append(ids, p.GetPost().GetId())
		// The soonest-ending posts on the board.
		s.setExpiry(ctx, deps, p.GetPost().GetId(), time.Now().Add(time.Duration(i+1)*time.Second+time.Minute))
	}
	// These posts end within minutes: once done, move them out of every
	// later test's expiry and reminder sweeps (the suite shares a database).
	defer func() {
		for _, id := range ids {
			s.setExpiry(ctx, deps, id, time.Now().AddDate(0, 0, 7))
		}
	}()
	deps.Catalog.Fail(ids[0])
	deps.Catalog.Fail(ids[1])

	_, err = deps.Svc.RemindExpiringPosts(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, s.outboxPayloads(ctx, deps, models.OutboxKindPostExpiring, ids[0]))
	require.Empty(t, s.outboxPayloads(ctx, deps, models.OutboxKindPostExpiring, ids[1]))
	require.Len(t, s.outboxPayloads(ctx, deps, models.OutboxKindPostExpiring, ids[2]), 1, "reached past the failing posts")
}

// The posting tables are under the same forced row-level security as
// every other tenancy table.
func (s *PostSuite) TestPaidPost_PostingTablesUnderForcedRLS() {
	t := s.T()
	ctx, deps, _ := s.start(t)
	var rows []struct {
		Relname             string
		Relrowsecurity      bool
		Relforcerowsecurity bool
	}
	require.NoError(t, s.sysDB(ctx, deps).Raw(`SELECT relname, relrowsecurity, relforcerowsecurity FROM pg_class
		WHERE relname IN ('ats_posts', 'ats_post_credits', 'ats_post_free_claims') AND relkind IN ('r', 'p')`).Scan(&rows).Error)
	require.Len(t, rows, 3)
	for _, r := range rows {
		require.True(t, r.Relrowsecurity && r.Relforcerowsecurity, fmt.Sprintf("%s: RLS enabled and forced", r.Relname))
	}
}
