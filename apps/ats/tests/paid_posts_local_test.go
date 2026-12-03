package tests

import (
	"context"
	"encoding/json"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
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

// receiptRows is the queued receipts of promptID.
func (s *PostSuite) receiptRows(ctx context.Context, deps *Deps, promptID string) []map[string]any {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND idempotency_key = ?", models.OutboxKindPaymentReceipt, "receipt:"+promptID).Find(&rows).Error)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.PayloadJSON), &m))
		out = append(out, m)
	}
	return out
}

// A Kenyan poster sees and pays job posts in KES (mobile money), may pay a
// pack by card in USD instead, and gets one receipt per paid checkout.
// Nigeria (local cards) is not offered USD.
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
	require.Equal(t, "KES 650", prices["post_7d"].GetDisplay())
	require.EqualValues(t, 65000, prices["post_7d"].GetAmountMinor())
	require.EqualValues(t, 500, prices["post_7d"].GetUsdCents())
	require.Equal(t, "KES 1,050", prices["post_14d"].GetDisplay())
	require.Equal(t, "KES 11,650", prices["post_30d_x10"].GetDisplay())

	// A 14-day post is paid (the free one is 7 days): KES 1,050.
	post, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	pay := post.GetPayment()
	require.Equal(t, "post_14d", pay.GetProductId())
	require.Equal(t, "KES", pay.GetCurrency())
	require.EqualValues(t, 105000, pay.GetAmountMinor())
	require.Equal(t, "KES 1,050", pay.GetDisplay())
	sess := deps.Checkout.Last()
	require.Equal(t, "KE", sess.Country)
	require.Equal(t, "KES", sess.Currency)
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), pay.GetPaymentId())
	require.NoError(t, err)
	require.Equal(t, int64(105000), row.AmountCents)
	require.Equal(t, "KES", row.Currency)

	// Paid (polled twice: the return page and the reconciler): one receipt.
	s.pay(ctx, deps, srv, poster, pay.GetPaymentId())
	_, err = deps.Svc.ReconcilePostPayments(ctx)
	require.NoError(t, err)
	receipts := s.receiptRows(ctx, deps, pay.GetPaymentId())
	require.Len(t, receipts, 1)
	require.Equal(t, "KES 1,050", receipts[0]["amount"])
	require.Equal(t, "Job post, 14 days", receipts[0]["item_name"])
	require.Equal(t, poster, receipts[0]["profile_id"])

	// A pack by card in USD instead.
	pack, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5", Currency: "USD"})
	require.NoError(t, err)
	require.Equal(t, "USD", pack.GetPayment().GetCurrency())
	require.EqualValues(t, 3400, pack.GetPayment().GetAmountMinor())
	require.Equal(t, "USD", deps.Checkout.Last().Currency)

	// Nigeria pays NGN by card; USD is not offered.
	ng := "poster-ng-" + util.IDString()
	deps.Emails.VerifyPhone(ng, newPhone())
	opened := deps.Checkout.Opened()
	_, err = srv.asIn(ng, "NG").BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_7d", Currency: "USD"})
	require.Equal(t, connect.CodeInvalidArgument, code(err), "%v", err)
	require.Equal(t, opened, deps.Checkout.Opened(), "no checkout opened")
}
