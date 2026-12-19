package tests

import (
	"context"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// asIn is as, for a caller the edge places in country (CF-IPCountry).
func (h hireServer) asIn(profile, country string) atsv1connect.AtsServiceClient {
	ic := connect.ClientInterceptor(func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("X-Profile-ID", profile)
				info.RequestHeader().Set("X-Tenant-ID", "stawicv-tenant")
				info.RequestHeader().Set("X-Partition-ID", "stawicv-partition")
				info.RequestHeader().Set("CF-IPCountry", country)
			}
			return next(ctx, spec)
		}
	})
	return atsv1connect.NewAtsServiceClient(connect.NewClient(connecthttp.NewTransport(h.http, h.url), ic))
}

// A Kenyan poster sees and pays job posts in KES (mobile money), may pay
// several posts by card in USD instead; n posts or months cost n times the
// one-post price in US dollars, converted once, one payment. Nigeria pays NGN by mobile money, or
// card in USD.
func (s *PostSuite) TestPaidPost_LocalPrices() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-ke-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.asIn(poster, "KE")

	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, "KES", cfg.GetCurrency())
	require.True(t, cfg.GetUsdCard())
	prices := map[string]*atsv1.PostPrice{}
	for _, p := range cfg.GetPrices() {
		prices[p.GetProductId()] = p
	}
	require.Equal(t, "KES 912", prices["post_14d"].GetDisplay())
	require.EqualValues(t, 91200, prices["post_14d"].GetAmountMinor())
	require.EqualValues(t, 700, prices["post_14d"].GetUsdCents())
	require.Equal(t, "KES 1,693", prices["post_30d"].GetDisplay())
	require.Equal(t, "KES 5,079", prices["post_90d"].GetDisplay(), "US$39, converted once: not 3 × KES 1,693")
	require.NotContains(t, prices, "post_7d", "the free length is not sold")

	// 3 jobs × 1 month by mobile money: one KES 5,079 payment.
	three, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_30d_x3"})
	require.NoError(t, err)
	require.Equal(t, "KES", three.GetPayment().GetCurrency())
	require.EqualValues(t, 507900, three.GetPayment().GetAmountMinor())
	require.Equal(t, "KES 5,079", three.GetPayment().GetDisplay())
	require.Equal(t, "KES", deps.Checkout.Last().Price.Currency)

	// A 14-day post is paid (the free one is 7 days): KES 912.
	post, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	pay := post.GetPayment()
	require.Equal(t, "post_14d", pay.GetProductId())
	require.Equal(t, "KES", pay.GetCurrency())
	require.EqualValues(t, 91200, pay.GetAmountMinor())
	require.Equal(t, "KES 912", pay.GetDisplay())
	sess := deps.Checkout.Last()
	require.Equal(t, "KE", sess.Country)
	require.Equal(t, "KES", sess.Price.Currency)
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), pay.GetPaymentId())
	require.NoError(t, err)
	require.Equal(t, int64(91200), row.AmountCents)
	require.Equal(t, "KES", row.Currency)

	// Paid (polled, then reconciled): the ledger keeps the charged amount.
	s.pay(ctx, deps, srv, poster, pay.GetPaymentId())
	_, err = deps.Svc.ReconcilePostPayments(ctx)
	require.NoError(t, err)
	paid, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), pay.GetPaymentId())
	require.NoError(t, err)
	require.Equal(t, "paid", string(paid.Status))
	require.Equal(t, int64(91200), paid.AmountCents)

	// A pack by card in USD instead.
	pack, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5", Currency: "USD"})
	require.NoError(t, err)
	require.Equal(t, "USD", pack.GetPayment().GetCurrency())
	require.EqualValues(t, 3500, pack.GetPayment().GetAmountMinor(), "5 × US$7")
	require.Equal(t, "USD", deps.Checkout.Last().Price.Currency)

	// Elsewhere: USD prices, no USD-card switch.
	fr, err := srv.asIn("poster-fr-"+util.IDString(), "FR").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, "USD", fr.GetCurrency())
	require.False(t, fr.GetUsdCard())
	for _, p := range fr.GetPrices() {
		require.Equal(t, "USD", p.GetCurrency())
		require.EqualValues(t, p.GetUsdCents(), p.GetAmountMinor())
	}

	// Nigeria pays NGN by mobile money, or card in USD; no other currency.
	ng := "poster-ng-" + util.IDString()
	deps.Emails.VerifyPhone(ng, "+2348031234567")
	opened := deps.Checkout.Opened()
	_, err = srv.asIn(ng, "NG").BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d", Currency: "KES"})
	require.Equal(t, connect.CodeInvalidArgument, code(err), "%v", err)
	require.Equal(t, opened, deps.Checkout.Opened(), "no checkout opened")
	ngPack, err := srv.asIn(ng, "NG").BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5"})
	require.NoError(t, err)
	require.Equal(t, "NGN", ngPack.GetPayment().GetCurrency())
	require.EqualValues(t, 4875800, ngPack.GetPayment().GetAmountMinor(), "US$35, converted once")
	require.Equal(t, "NG", deps.Checkout.Last().Country)
	require.Equal(t, "NGN", deps.Checkout.Last().Price.Currency)
	ngCard, err := srv.asIn(ng, "NG").BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5", Currency: "USD"})
	require.NoError(t, err)
	require.Equal(t, "USD", ngCard.GetPayment().GetCurrency())
	require.EqualValues(t, 3500, ngCard.GetPayment().GetAmountMinor())
}
