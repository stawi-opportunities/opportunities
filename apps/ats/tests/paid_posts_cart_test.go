package tests

import (
	"net/http"
	"time"

	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// One payment buys jobs × length: it is charged once at unit × periods ×
// jobs, grants one credit per job, each good for the whole length, and
// grants them once however often the payment is seen. A refund withdraws
// every credit the payment granted.
func (s *PostSuite) TestPaidPost_JobsTimesLengthPaidOnce() {
	for _, tc := range []struct {
		name        string
		product     string
		cents       int64
		posts, days int32
	}{
		{"1 job × 1 month", "post_30d", 1300, 1, 30},
		{"1 job × 3 months", "post_90d", 3900, 1, 90},
		{"3 jobs × 1 month", "post_30d_x3", 3900, 3, 30},
		{"3 jobs × 2 months", "post_60d_x3", 7800, 3, 60},
		{"4 jobs × 14 days", "post_14d_x4", 2800, 4, 14},
		{"1 job × 14 days", "post_14d", 700, 1, 14},
	} {
		s.Run(tc.name, func() {
			t := s.T()
			ctx, deps, srv := s.start(t)
			poster := "poster-" + util.IDString()
			deps.Emails.VerifyPhone(poster, newPhone())
			me := srv.as(poster, "")
			_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // the free post
			require.NoError(t, err)

			bought, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: tc.product})
			require.NoError(t, err)
			prompt := bought.GetPayment().GetPaymentId()
			row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
			require.NoError(t, err)
			require.Equal(t, tc.cents, row.AmountCents, "one checkout for the whole cart")
			require.Equal(t, tc.product, row.PlanID)

			s.pay(ctx, deps, srv, poster, prompt)
			// Seen again: the return page, the sweep, a replayed webhook
			// that re-fulfils the checkout.
			deps.Checkout.Pay(prompt)
			_, err = me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: prompt})
			require.NoError(t, err)
			_, err = deps.Svc.ReconcilePostPayments(ctx)
			require.NoError(t, err)
			require.NoError(t, deps.Svc.FulfillOneTime(ctx, poster, tc.product, prompt))

			cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
			require.NoError(t, err)
			require.Equal(t, []*atsv1.PostCredits{{Days: tc.days, Count: tc.posts}}, protoCredits(cfg),
				"one credit per job, each for the whole length, granted once")

			// A post on one of them runs the whole length.
			post, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: tc.days})
			require.NoError(t, err)
			require.Nil(t, post.GetPayment(), "paid by the credit")
			require.Equal(t, "open", post.GetPost().GetStatus())
			require.WithinDuration(t, time.Now().AddDate(0, 0, int(tc.days)), expiresAt(t, post.GetPost()), time.Hour)

			status, out := s.adminRefund(ctx, deps, prompt)
			require.Equal(t, http.StatusOK, status)
			require.Equal(t, []any{post.GetPost().GetId()}, out["posts_taken_down"])
			cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
			require.NoError(t, err)
			require.Empty(t, cfg.GetCredits(), "the refund withdraws every credit of the payment")
			got, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
			require.NoError(t, err)
			require.Equal(t, billing.StatusRefunded, got.Status)
		})
	}
}

// A purchase from an earlier price list (7-day posts, packs) is no longer
// sold, but a payment of one still grants what it bought, once.
func (s *PostSuite) TestPaidPost_LegacyProductStillGranted() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // makes the workspace
	require.NoError(t, err)

	_, err = me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_7d_x5"})
	require.Error(t, err, "no longer sold")

	prompt := "chk_legacy_" + util.IDString()
	for range 2 {
		require.NoError(t, deps.Svc.FulfillOneTime(ctx, poster, "post_7d_x5", prompt))
	}
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 7, Count: 5}}, protoCredits(cfg))

	require.NoError(t, deps.Svc.FulfillOneTime(ctx, poster, "ats_report", "chk_other_"+util.IDString()))
	cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 7, Count: 5}}, protoCredits(cfg), "not a posting product")
}

// Posting a job can pay for several at once: one checkout for all of them,
// this post goes up when it is paid and the rest wait as credits. Paying
// for an unpaid post again keeps the choice. A refund undoes all of it.
func (s *PostSuite) TestPaidPost_SeveralJobsPaidWithThePost() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")

	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30, Posts: 11})
	require.Error(t, err, "more than one purchase holds")
	_, err = me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30, Posts: -1})
	require.Error(t, err)

	made, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30, Posts: 3})
	require.NoError(t, err)
	require.Equal(t, "post_30d_x3", made.GetPayment().GetProductId())
	require.EqualValues(t, 3900, made.GetPayment().GetAmountMinor())
	require.Equal(t, "awaiting_payment", made.GetPost().GetStatus())
	id := made.GetPost().GetId()

	again, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 60, Posts: 2})
	require.NoError(t, err)
	require.Equal(t, "post_60d_x2", again.GetPayment().GetProductId())
	require.EqualValues(t, 5200, again.GetPayment().GetAmountMinor())
	prompt := again.GetPayment().GetPaymentId()
	s.pay(ctx, deps, srv, poster, prompt)

	up, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "open", up.GetPost().GetStatus())
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 60, Count: 1}}, protoCredits(cfg), "one job is left to post")
	require.True(t, cfg.GetFreePostAvailable(), "paying does not use the free post")

	// Asking for two more while one is in hand is a new purchase.
	more, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 60, Posts: 2})
	require.NoError(t, err)
	require.Equal(t, "post_60d_x2", more.GetPayment().GetProductId())

	status, out := s.adminRefund(ctx, deps, prompt)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []any{id}, out["posts_taken_down"])
	cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, cfg.GetCredits())
}
