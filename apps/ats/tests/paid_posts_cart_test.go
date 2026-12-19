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
		{"1 job × 1 month", "post_30d", 1200, 1, 30},
		{"1 job × 3 months", "post_90d", 3600, 1, 90},
		{"3 jobs × 1 month", "post_30d_x3", 3600, 3, 30},
		{"3 jobs × 2 months", "post_60d_x3", 7200, 3, 60},
		{"4 jobs × 14 days", "post_14d_x4", 3200, 4, 14},
		{"1 job × 14 days", "post_14d", 800, 1, 14},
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
