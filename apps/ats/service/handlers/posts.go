package handlers

import (
	"context"
	"time"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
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
	durations := make([]int32, len(business.PostDurations))
	for i, d := range business.PostDurations {
		durations[i] = int32(d) //nolint:gosec // 14, 21 or 30
	}
	return &atsv1.GetPostingConfigResponse{
		Enabled:             true,
		Blocker:             cfg.Blocker,
		VerifiedPhones:      cfg.VerifiedPhones,
		DurationDays:        durations,
		DefaultDurationDays: business.DefaultPostDays,
		PostsPerDay:         int32(cfg.Limits.PerPosterPerDay), //nolint:gosec // small configured limit
		OpenPostsMax:        int32(cfg.Limits.OpenPerPoster),   //nolint:gosec // small configured limit
		DescriptionMin:      business.PostDescriptionMin,
		DescriptionMax:      business.PostDescriptionMax,
	}, nil
}

func (s *ConnectServer) CreatePost(ctx context.Context, req *atsv1.CreatePostRequest) (*atsv1.CreatePostResponse, error) {
	pj, err := s.svc.CreatePost(ctx, postInput(req.GetPost()), req.GetDurationDays())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.CreatePostResponse{Post: postProto(*pj, time.Now().UTC())}, nil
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
	pj, err := s.svc.RenewMyPost(ctx, req.GetId(), req.GetDurationDays())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.RenewMyPostResponse{Post: postProto(*pj, time.Now().UTC())}, nil
}

func postInput(p *atsv1.PostInput) business.PostInput {
	return business.PostInput{
		Occupation: p.GetOccupation(), Title: p.GetTitle(), Description: p.GetDescription(),
		Town: p.GetTown(), Country: p.GetCountry(),
		PayMin: p.GetPay().GetMin(), PayMax: p.GetPay().GetMax(),
		PayCurrency: p.GetPay().GetCurrency(), PayPeriod: p.GetPay().GetPeriod(),
		EmploymentType: p.GetEmploymentType(), StartDate: p.GetStartDate(),
		ContactPhone: p.GetContactPhone(), ContactMethod: p.GetContactMethod(), BusinessName: p.GetBusinessName(),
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
	}
	out := &atsv1.Post{
		Id: j.ID, Occupation: p.Occupation, Title: j.Title, Description: j.Description,
		Town: j.Location, Country: p.Country, EmploymentType: p.EmploymentType,
		ContactPhone: p.ContactPhone, ContactMethod: p.ContactMethod, BusinessName: j.EmployerName,
		Status: status, ExpiresAt: fmtTime(p.ExpiresAt), CreatedAt: fmtTime(p.CreatedAt),
		UpdatedAt: fmtTime(j.ModifiedAt), HoldReason: p.HoldReason, Renewable: business.Renewable(p, now),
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
		StartDate: in.StartDate, ContactPhone: in.ContactPhone, ContactMethod: in.ContactMethod,
	}
	if in.PayMin > 0 || in.PayMax > 0 {
		post.Pay = &atsv1.Pay{Min: in.PayMin, Max: in.PayMax, Period: in.PayPeriod}
	}
	return &atsv1.ClaimPostDraftResponse{Post: post, ExpiresAt: fmtTime(expires)}, nil
}
