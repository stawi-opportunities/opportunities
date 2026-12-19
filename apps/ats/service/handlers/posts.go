package handlers

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
)

// --- Free job posts (self-service) ---

func (s *ConnectServer) GetPostingConfig(ctx context.Context, _ *atsv1.GetPostingConfigRequest) (*atsv1.GetPostingConfigResponse, error) {
	cfg, err := s.svc.GetPostingConfig(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	if !cfg.Enabled {
		return &atsv1.GetPostingConfigResponse{}, nil
	}
	days := business.PostDurations()
	durations := make([]int32, len(days))
	for i, d := range days {
		durations[i] = int32(d) //nolint:gosec // a few days to a month
	}
	catalog := billing.Posting()
	country := edgeCountry(ctx)
	var prices []*atsv1.PostPrice
	payerPrices, rate := s.svc.PostingPrices(ctx, country)
	for _, p := range catalog.Products() {
		local := payerPrices[p.ID]
		prices = append(prices, &atsv1.PostPrice{
			ProductId: string(p.ID), Days: int32(p.Days), Posts: int32(p.Posts), //nolint:gosec // small catalog values
			UsdCents:    int32(p.USDCents), //nolint:gosec // small catalog values
			AmountMinor: local.AmountMinor, Currency: local.Currency,
			Display: billing.FormatPrice(local.AmountMinor, local.Currency),
		})
	}
	var credits []*atsv1.PostCredits
	for _, d := range days {
		if n := cfg.Credits[d]; n > 0 {
			credits = append(credits, &atsv1.PostCredits{Days: int32(d), Count: int32(n)}) //nolint:gosec // small counts
		}
	}
	defaultDays := business.DefaultPostDays()
	if !cfg.FreePostAvailable && cfg.Credits[defaultDays] == 0 {
		defaultDays = business.DefaultPaidPostDays()
	}
	return &atsv1.GetPostingConfigResponse{
		Enabled:             true,
		Blocker:             cfg.Blocker,
		WorkspaceId:         cfg.WorkspaceID,
		DurationDays:        durations,
		DefaultDurationDays: int32(defaultDays),      //nolint:gosec // a few days to months
		MaxPostsPerPurchase: int32(catalog.MaxPosts), //nolint:gosec // small catalog value
		FreePostAvailable:   cfg.FreePostAvailable,
		FreePostDays:        int32(catalog.FreePostDays), //nolint:gosec // a few days
		Prices:              prices,
		Credits:             credits,
		Currency:            chargeCurrency(prices),
		UsdCard:             chargeCurrency(prices) != billing.CurrencyUSD,
		Rate:                rateProto(rate),
		PaidAvailable:       cfg.PaidAvailable,
		PostsPerDay:         int32(cfg.Limits.PerPosterPerDay), //nolint:gosec // small configured limit
		OpenPostsMax:        int32(cfg.Limits.OpenPerPoster),   //nolint:gosec // small configured limit
		DescriptionMin:      business.PostDescriptionMin,
		DescriptionMax:      business.PostDescriptionMax,
	}, nil
}

func (s *ConnectServer) CreatePost(ctx context.Context, req *atsv1.CreatePostRequest) (*atsv1.CreatePostResponse, error) {
	ctx = withPayer(ctx, req.GetCurrency(), req.GetRateId())
	reply := func(pj *repository.PostedJob, payment *business.PostPayment) *atsv1.CreatePostResponse {
		return &atsv1.CreatePostResponse{Post: postProto(*pj, time.Now().UTC()), Payment: paymentProto(payment)}
	}
	ctx = business.WithPostReply(ctx, storedReply(reply))
	pj, payment, err := s.svc.CreatePost(ctx, postInput(req.GetPost()), req.GetDurationDays(), req.GetPosts(), req.GetDraftToken(), req.GetCheckSimilar())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return reply(pj, payment), nil
}

func (s *ConnectServer) ListMyPosts(ctx context.Context, req *atsv1.ListMyPostsRequest) (*atsv1.ListMyPostsResponse, error) {
	rows, next, err := s.svc.ListMyPosts(ctx, req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	now := time.Now().UTC()
	out := make([]*atsv1.Post, len(rows))
	for i, r := range rows {
		out[i] = postProto(r, now)
	}
	return &atsv1.ListMyPostsResponse{Posts: out, NextPageToken: next}, nil
}

func (s *ConnectServer) GetMyPost(ctx context.Context, req *atsv1.GetMyPostRequest) (*atsv1.GetMyPostResponse, error) {
	pj, err := s.svc.GetMyPost(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetMyPostResponse{Post: postProto(*pj, time.Now().UTC())}, nil
}

func (s *ConnectServer) UpdateMyPost(ctx context.Context, req *atsv1.UpdateMyPostRequest) (*atsv1.UpdateMyPostResponse, error) {
	pj, err := s.svc.UpdateMyPost(ctx, req.GetId(), postInput(req.GetPost()))
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.UpdateMyPostResponse{Post: postProto(*pj, time.Now().UTC())}, nil
}

func (s *ConnectServer) CloseMyPost(ctx context.Context, req *atsv1.CloseMyPostRequest) (*atsv1.CloseMyPostResponse, error) {
	pj, err := s.svc.CloseMyPost(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.CloseMyPostResponse{Post: postProto(*pj, time.Now().UTC())}, nil
}

func (s *ConnectServer) RenewMyPost(ctx context.Context, req *atsv1.RenewMyPostRequest) (*atsv1.RenewMyPostResponse, error) {
	ctx = withPayer(ctx, req.GetCurrency(), req.GetRateId())
	reply := func(pj *repository.PostedJob, payment *business.PostPayment) *atsv1.RenewMyPostResponse {
		return &atsv1.RenewMyPostResponse{Post: postProto(*pj, time.Now().UTC()), Payment: paymentProto(payment)}
	}
	ctx = business.WithPostReply(ctx, storedReply(reply))
	pj, payment, err := s.svc.RenewMyPost(ctx, req.GetId(), req.GetDurationDays(), req.GetPosts())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return reply(pj, payment), nil
}

// storedReply is reply in the form the idempotency store replays.
func storedReply[M proto.Message](reply func(*repository.PostedJob, *business.PostPayment) M) business.PostReply {
	return func(pj *repository.PostedJob, payment *business.PostPayment) (string, error) {
		out, err := protojson.Marshal(reply(pj, payment))
		return string(out), err
	}
}

func (s *ConnectServer) BuyPostPack(ctx context.Context, req *atsv1.BuyPostPackRequest) (*atsv1.BuyPostPackResponse, error) {
	ctx = withPayer(ctx, req.GetCurrency(), req.GetRateId())
	payment, err := s.svc.BuyPostPack(ctx, req.GetProductId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.BuyPostPackResponse{Payment: paymentProto(payment)}, nil
}

func (s *ConnectServer) GetPostPayment(ctx context.Context, req *atsv1.GetPostPaymentRequest) (*atsv1.GetPostPaymentResponse, error) {
	st, err := s.svc.GetPostPayment(ctx, req.GetPaymentId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetPostPaymentResponse{Status: string(st.Status), ProductId: st.ProductID, PostId: st.PostID}, nil
}

func paymentProto(p *business.PostPayment) *atsv1.PostPayment {
	if p == nil {
		return nil
	}
	return &atsv1.PostPayment{
		PaymentId: p.PromptID, ProductId: p.ProductID, RedirectUrl: p.RedirectURL,
		UsdCents: int32(p.USDCents), Days: int32(p.Days), Posts: int32(p.Posts), //nolint:gosec // small catalog values
		AmountMinor: p.AmountMinor, Currency: p.Currency, Display: billing.FormatPrice(p.AmountMinor, p.Currency),
	}
}

// edgeCountry is the caller's country as the edge reports it
// (CF-IPCountry: Cloudflare sets it, and the API is reachable only through
// the Cloudflare tunnel).
func edgeCountry(ctx context.Context) string {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(info.RequestHeader().Get("CF-IPCountry")))
}

// withPayer puts the caller's country, chosen currency and the rate they
// were shown on ctx for the posting checkout.
func withPayer(ctx context.Context, currency, rateID string) context.Context {
	return billing.WithPayer(ctx, billing.Payer{Country: edgeCountry(ctx), Currency: currency, RateID: rateID})
}

func postInput(p *atsv1.PostInput) business.PostInput {
	return business.PostInput{
		Occupation: p.GetOccupation(), Title: p.GetTitle(), Description: p.GetDescription(),
		Town: p.GetTown(), Country: p.GetCountry(),
		PayMin: p.GetPay().GetMin(), PayMax: p.GetPay().GetMax(),
		PayCurrency: p.GetPay().GetCurrency(), PayPeriod: p.GetPay().GetPeriod(),
		EmploymentType: p.GetEmploymentType(), StartDate: p.GetStartDate(),
		BusinessName: p.GetBusinessName(),
	}
}

func postProto(pj repository.PostedJob, now time.Time) *atsv1.Post {
	j, p := pj.Job, pj.Post
	status := "open"
	switch p.ClosedReason {
	case models.PostClosedByPoster:
		status = "closed"
	case models.PostExpired:
		status = "expired"
	case models.PostUnpaid:
		status = "awaiting_payment"
	case models.PostRefunded:
		status = "refunded"
	}
	out := &atsv1.Post{
		Id: j.ID, Occupation: p.Occupation, Title: j.Title, Description: j.Description,
		Town: j.Location, Country: p.Country, EmploymentType: p.EmploymentType,
		BusinessName: j.EmployerName, WorkspaceId: pj.WorkspaceID,
		Status: status, ExpiresAt: fmtTime(p.ExpiresAt), CreatedAt: fmtTime(p.CreatedAt),
		UpdatedAt: fmtTime(j.ModifiedAt), HoldReason: p.HoldReason, Renewable: business.Renewable(p, now),
		Free: p.Free, PendingPaymentId: p.PendingPromptID,
	}
	if p.PayMin > 0 || p.PayMax > 0 {
		out.Pay = &atsv1.Pay{Min: p.PayMin, Max: p.PayMax, Currency: p.PayCurrency, Period: p.PayPeriod}
	}
	if p.StartDate != nil {
		out.StartDate = p.StartDate.Format(time.DateOnly)
	}
	return out
}

func (s *ConnectServer) ClaimPostDraft(ctx context.Context, req *atsv1.ClaimPostDraftRequest) (*atsv1.ClaimPostDraftResponse, error) {
	in, expires, err := s.svc.ClaimPostDraft(ctx, req.GetToken())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	post := &atsv1.PostInput{
		Occupation: in.Occupation, Description: in.Description, Town: in.Town, Country: in.Country,
		StartDate: in.StartDate,
	}
	if in.PayMin > 0 || in.PayMax > 0 {
		post.Pay = &atsv1.Pay{Min: in.PayMin, Max: in.PayMax, Period: in.PayPeriod}
	}
	return &atsv1.ClaimPostDraftResponse{Post: post, ExpiresAt: fmtTime(expires)}, nil
}

// chargeCurrency is the currency the caller's prices are in (the first
// product's; every product is priced the same way).
func chargeCurrency(prices []*atsv1.PostPrice) string {
	if len(prices) > 0 && prices[0].GetCurrency() != "" {
		return prices[0].GetCurrency()
	}
	return billing.CurrencyUSD
}

func rateProto(q fx.Quote) *atsv1.ExchangeRate {
	if q.RateID == "" {
		return nil
	}
	return &atsv1.ExchangeRate{Currency: q.Currency, Micros: float64(q.Micros), Id: q.RateID}
}
