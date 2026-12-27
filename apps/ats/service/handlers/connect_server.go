package handlers

import (
	"context"
	"math"

	"connectrpc.com/connect/v2"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// ConnectServer implements atsv1connect.AtsServiceHandler.
type ConnectServer struct {
	atsv1connect.UnimplementedAtsServiceHandler
	svc *business.Service
}

// NewConnectServer constructs the Connect ATS service.
func NewConnectServer(svc *business.Service) *ConnectServer {
	return &ConnectServer{svc: svc}
}

func (s *ConnectServer) GetDashboard(ctx context.Context, _ *atsv1.GetDashboardRequest) (*atsv1.GetDashboardResponse, error) {
	d, err := s.svc.Dashboard(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetDashboardResponse{Dashboard: dashboardProto(d)}, nil
}

func (s *ConnectServer) ListJobs(ctx context.Context, req *atsv1.ListJobsRequest) (*atsv1.ListJobsResponse, error) {
	jobs, next, err := s.svc.ListJobs(ctx, req.GetStatus(), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Job, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, jobProto(j))
	}
	return &atsv1.ListJobsResponse{Jobs: out, NextPageToken: next}, nil
}

func (s *ConnectServer) CreateJob(ctx context.Context, req *atsv1.CreateJobRequest) (*atsv1.CreateJobResponse, error) {
	j, err := s.svc.CreateJob(ctx, business.CreateJobInput{
		Title: req.GetTitle(), Description: req.GetDescription(),
		Location: req.GetLocation(), Status: req.GetStatus(), EmployerName: req.GetEmployerName(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.CreateJobResponse{Job: jobProto(j)}, nil
}

func (s *ConnectServer) GetJob(ctx context.Context, req *atsv1.GetJobRequest) (*atsv1.GetJobResponse, error) {
	j, err := s.svc.GetJob(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetJobResponse{Job: jobProto(j)}, nil
}

func (s *ConnectServer) UpdateJob(ctx context.Context, req *atsv1.UpdateJobRequest) (*atsv1.UpdateJobResponse, error) {
	in := business.UpdateJobInput{}
	if req.Title != nil {
		v := req.GetTitle()
		in.Title = &v
	}
	if req.Description != nil {
		v := req.GetDescription()
		in.Description = &v
	}
	if req.Location != nil {
		v := req.GetLocation()
		in.Location = &v
	}
	if req.Status != nil {
		v := req.GetStatus()
		in.Status = &v
	}
	if req.EmployerName != nil {
		v := req.GetEmployerName()
		in.EmployerName = &v
	}
	j, err := s.svc.UpdateJob(ctx, req.GetId(), in)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.UpdateJobResponse{Job: jobProto(j)}, nil
}

func (s *ConnectServer) CloseJob(ctx context.Context, req *atsv1.CloseJobRequest) (*atsv1.CloseJobResponse, error) {
	j, err := s.svc.CloseJob(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.CloseJobResponse{Job: jobProto(j)}, nil
}

func (s *ConnectServer) PublishJob(ctx context.Context, req *atsv1.PublishJobRequest) (*atsv1.PublishJobResponse, error) {
	j, err := s.svc.PublishJob(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.PublishJobResponse{Job: jobProto(j)}, nil
}

func (s *ConnectServer) UnpublishJob(ctx context.Context, req *atsv1.UnpublishJobRequest) (*atsv1.UnpublishJobResponse, error) {
	j, err := s.svc.UnpublishJob(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.UnpublishJobResponse{Job: jobProto(j)}, nil
}

func (s *ConnectServer) ListApplications(ctx context.Context, req *atsv1.ListApplicationsRequest) (*atsv1.ListApplicationsResponse, error) {
	apps, next, err := s.svc.ListApplications(ctx, req.GetJobId(), req.GetStage(), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Application, 0, len(apps))
	for _, a := range apps {
		out = append(out, appProto(a))
	}
	return &atsv1.ListApplicationsResponse{Applications: out, NextPageToken: next}, nil
}

func (s *ConnectServer) CreateApplication(ctx context.Context, req *atsv1.CreateApplicationRequest) (*atsv1.CreateApplicationResponse, error) {
	a, err := s.svc.CreateApplication(ctx, business.CreateApplicationInput{
		JobID: req.GetJobId(), ProfileID: req.GetProfileId(), CandidateID: req.GetCandidateId(),
		Source: req.GetSource(), SourceRef: req.GetSourceRef(), Summary: req.GetSummary(), Score: req.GetScore(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.CreateApplicationResponse{Application: appProto(a)}, nil
}

func (s *ConnectServer) GetApplication(ctx context.Context, req *atsv1.GetApplicationRequest) (*atsv1.GetApplicationResponse, error) {
	a, err := s.svc.GetApplication(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetApplicationResponse{Application: appProto(a)}, nil
}

func (s *ConnectServer) GetApplicantPortfolio(ctx context.Context, req *atsv1.GetApplicantPortfolioRequest) (*atsv1.GetApplicantPortfolioResponse, error) {
	p, err := s.svc.ApplicantPortfolio(ctx, req.GetApplicationId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := &atsv1.GetApplicantPortfolioResponse{}
	for _, ph := range p.Photos {
		out.Photos = append(out.Photos, &atsv1.PortfolioPhoto{
			Id: ph.ID, Caption: ph.Caption, Url: ph.URL, ThumbUrl: ph.ThumbURL,
			Width: int32(ph.Width), Height: int32(ph.Height), //nolint:gosec // photo dimensions are ≤ 1600
		})
	}
	for _, w := range p.Work {
		out.Work = append(out.Work, &atsv1.PortfolioWork{Title: w.Title, Where: w.Where, When: w.When, Description: w.Description})
	}
	for _, l := range p.Links {
		out.Links = append(out.Links, &atsv1.PortfolioLink{Url: l.URL, Label: l.Label})
	}
	return out, nil
}

func (s *ConnectServer) AdvanceApplication(ctx context.Context, req *atsv1.AdvanceApplicationRequest) (*atsv1.AdvanceApplicationResponse, error) {
	a, err := s.svc.Advance(ctx, req.GetId(), req.GetToStage(), req.GetNote())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.AdvanceApplicationResponse{Application: appProto(a)}, nil
}

func (s *ConnectServer) HireApplication(ctx context.Context, req *atsv1.HireApplicationRequest) (*atsv1.HireApplicationResponse, error) {
	a, h, err := s.svc.Hire(ctx, req.GetId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.HireApplicationResponse{
		Application: appProto(a), HireOutcome: hireProto(h),
	}, nil
}

func (s *ConnectServer) ListTalent(ctx context.Context, req *atsv1.ListTalentRequest) (*atsv1.ListTalentResponse, error) {
	hits, err := s.svc.ListTalent(ctx, req.GetJobId(), int(req.GetLimit()))
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.TalentHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, talentProto(h))
	}
	return &atsv1.ListTalentResponse{Talent: out}, nil
}

func (s *ConnectServer) AddTalent(ctx context.Context, req *atsv1.AddTalentRequest) (*atsv1.AddTalentResponse, error) {
	hit := req.GetHit()
	if hit == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "ats: invalid: hit required").WithCause(models.ErrInvalid)
	}
	a, err := s.svc.AddTalent(ctx, req.GetJobId(), models.TalentHit{
		ProfileID: hit.GetProfileId(), CandidateID: hit.GetCandidateId(),
		Score: hit.GetScore(), Summary: hit.GetSummary(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.AddTalentResponse{Application: appProto(a)}, nil
}

func (s *ConnectServer) ListInterviews(ctx context.Context, req *atsv1.ListInterviewsRequest) (*atsv1.ListInterviewsResponse, error) {
	rows, err := s.svc.ListInterviews(ctx, req.GetApplicationId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Interview, 0, len(rows))
	for _, iv := range rows {
		out = append(out, interviewProto(iv))
	}
	return &atsv1.ListInterviewsResponse{Interviews: out}, nil
}

func (s *ConnectServer) ProposeInterview(ctx context.Context, req *atsv1.ProposeInterviewRequest) (*atsv1.ProposeInterviewResponse, error) {
	iv, err := s.svc.ProposeInterview(ctx, business.ProposeInterviewInput{
		ApplicationID: req.GetApplicationId(), Type: req.GetType(),
		DurationMin: int(req.GetDurationMin()), Panel: req.GetPanel(),
		Location: req.GetLocation(), VideoURL: req.GetVideoUrl(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.ProposeInterviewResponse{Interview: interviewProto(iv)}, nil
}

func (s *ConnectServer) ListInterviewSlots(ctx context.Context, req *atsv1.ListInterviewSlotsRequest) (*atsv1.ListInterviewSlotsResponse, error) {
	slots, err := s.svc.ListSlots(ctx, req.GetInterviewId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Slot, 0, len(slots))
	for _, sl := range slots {
		out = append(out, &atsv1.Slot{Start: fmtTime(sl.Start), End: fmtTime(sl.End)})
	}
	return &atsv1.ListInterviewSlotsResponse{Slots: out}, nil
}

func (s *ConnectServer) BookInterview(ctx context.Context, req *atsv1.BookInterviewRequest) (*atsv1.BookInterviewResponse, error) {
	start, err := parseTime(req.GetStart())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	end, err := parseTime(req.GetEnd())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	iv, err := s.svc.BookInterview(ctx, business.BookInterviewInput{
		InterviewID: req.GetInterviewId(), Start: start, End: end,
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.BookInterviewResponse{Interview: interviewProto(iv)}, nil
}

func (s *ConnectServer) GetInterviewICS(ctx context.Context, req *atsv1.GetInterviewICSRequest) (*atsv1.GetInterviewICSResponse, error) {
	ics, err := s.svc.GetInterviewICS(ctx, req.GetInterviewId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetInterviewICSResponse{Ics: ics}, nil
}

func (s *ConnectServer) GetMyAvailability(ctx context.Context, _ *atsv1.GetMyAvailabilityRequest) (*atsv1.GetMyAvailabilityResponse, error) {
	a, err := s.svc.GetMyAvailability(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetMyAvailabilityResponse{Availability: availabilityProto(a)}, nil
}

func (s *ConnectServer) SetMyAvailability(ctx context.Context, req *atsv1.SetMyAvailabilityRequest) (*atsv1.SetMyAvailabilityResponse, error) {
	rules := make([]models.WeekRule, 0, len(req.GetRules()))
	for _, r := range req.GetRules() {
		rules = append(rules, models.WeekRule{Weekday: int(r.GetWeekday()), Start: r.GetStart(), End: r.GetEnd()})
	}
	ex := make([]models.ExceptionDay, 0, len(req.GetExceptions()))
	for _, e := range req.GetExceptions() {
		ex = append(ex, models.ExceptionDay{Date: e.GetDate(), Blocked: e.GetBlocked()})
	}
	a, err := s.svc.SetAvailability(ctx, business.SetAvailabilityInput{
		Timezone: req.GetTimezone(), Rules: rules, Exceptions: ex,
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.SetMyAvailabilityResponse{Availability: availabilityProto(a)}, nil
}

func (s *ConnectServer) ListMyApplications(ctx context.Context, req *atsv1.ListMyApplicationsRequest) (*atsv1.ListMyApplicationsResponse, error) {
	apps, next, err := s.svc.MyApplications(ctx, req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Application, 0, len(apps))
	for _, a := range apps {
		out = append(out, appDTOProto(a))
	}
	return &atsv1.ListMyApplicationsResponse{Applications: out, NextPageToken: next}, nil
}

// DeleteMyApplications withdraws and anonymises the caller's applications at
// every employer (part of deleting their account).
func (s *ConnectServer) DeleteMyApplications(ctx context.Context, _ *atsv1.DeleteMyApplicationsRequest) (*atsv1.DeleteMyApplicationsResponse, error) {
	res, err := s.svc.DeleteMyApplications(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.DeleteMyApplicationsResponse{
		Applications:       int32(min(res.Applications, math.MaxInt32)),       //nolint:gosec // bounded above
		InterviewsCanceled: int32(min(res.InterviewsCanceled, math.MaxInt32)), //nolint:gosec // bounded above
	}, nil
}

func (s *ConnectServer) ApplyToJob(ctx context.Context, req *atsv1.ApplyToJobRequest) (*atsv1.ApplyToJobResponse, error) {
	a, created, err := s.svc.ApplyToJob(ctx, business.ApplyInput{
		JobID: req.GetJobId(), Consent: req.GetConsent(), CoverNote: req.GetCoverNote(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := appProto(a)
	// The candidate's view: no employer notes.
	out.Summary, out.Score, out.SourceRef = "", 0, ""
	return &atsv1.ApplyToJobResponse{Application: out, Created: created}, nil
}

func (s *ConnectServer) ScreenSummary(ctx context.Context, req *atsv1.ScreenSummaryRequest) (*atsv1.ScreenSummaryResponse, error) {
	text, err := s.svc.ScreenSummary(ctx, req.GetApplicationId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.ScreenSummaryResponse{Summary: text}, nil
}

// --- Workspaces ---

func (s *ConnectServer) CreateWorkspace(ctx context.Context, req *atsv1.CreateWorkspaceRequest) (*atsv1.CreateWorkspaceResponse, error) {
	ws, created, err := s.svc.CreateWorkspace(ctx, req.GetName())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.CreateWorkspaceResponse{Workspace: workspaceProto(ws, models.RoleOwner), Created: created}, nil
}

func (s *ConnectServer) ListMyWorkspaces(ctx context.Context, _ *atsv1.ListMyWorkspacesRequest) (*atsv1.ListMyWorkspacesResponse, error) {
	rows, err := s.svc.ListMyWorkspaces(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Workspace, 0, len(rows))
	for _, r := range rows {
		out = append(out, workspaceProto(r.Workspace, r.Role))
	}
	return &atsv1.ListMyWorkspacesResponse{Workspaces: out}, nil
}

func (s *ConnectServer) AcceptInvite(ctx context.Context, req *atsv1.AcceptInviteRequest) (*atsv1.AcceptInviteResponse, error) {
	ws, role, err := s.svc.AcceptInvite(ctx, req.GetToken())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.AcceptInviteResponse{Workspace: workspaceProto(ws, role)}, nil
}

func (s *ConnectServer) ListMembers(ctx context.Context, _ *atsv1.ListMembersRequest) (*atsv1.ListMembersResponse, error) {
	rows, err := s.svc.ListMembers(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Member, 0, len(rows))
	for _, m := range rows {
		out = append(out, memberProto(m))
	}
	return &atsv1.ListMembersResponse{Members: out}, nil
}

func (s *ConnectServer) InviteMember(ctx context.Context, req *atsv1.InviteMemberRequest) (*atsv1.InviteMemberResponse, error) {
	res, err := s.svc.InviteMember(ctx, req.GetEmail(), req.GetRole())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.InviteMemberResponse{Invite: inviteProto(res.Invite), InviteUrl: res.URL}, nil
}

func (s *ConnectServer) ListInvites(ctx context.Context, _ *atsv1.ListInvitesRequest) (*atsv1.ListInvitesResponse, error) {
	rows, err := s.svc.ListInvites(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Invite, 0, len(rows))
	for _, inv := range rows {
		out = append(out, inviteProto(inv))
	}
	return &atsv1.ListInvitesResponse{Invites: out}, nil
}

func (s *ConnectServer) RevokeInvite(ctx context.Context, req *atsv1.RevokeInviteRequest) (*atsv1.RevokeInviteResponse, error) {
	if err := s.svc.RevokeInvite(ctx, req.GetId()); err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.RevokeInviteResponse{}, nil
}

func (s *ConnectServer) ChangeMemberRole(ctx context.Context, req *atsv1.ChangeMemberRoleRequest) (*atsv1.ChangeMemberRoleResponse, error) {
	m, err := s.svc.ChangeMemberRole(ctx, req.GetProfileId(), req.GetRole())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.ChangeMemberRoleResponse{Member: memberProto(m)}, nil
}

func (s *ConnectServer) RemoveMember(ctx context.Context, req *atsv1.RemoveMemberRequest) (*atsv1.RemoveMemberResponse, error) {
	if err := s.svc.RemoveMember(ctx, req.GetProfileId()); err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.RemoveMemberResponse{}, nil
}

func (s *ConnectServer) GetCompanyProfile(ctx context.Context, _ *atsv1.GetCompanyProfileRequest) (*atsv1.GetCompanyProfileResponse, error) {
	p, err := s.svc.GetCompanyProfile(ctx)
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.GetCompanyProfileResponse{Company: companyProfileProto(p)}, nil
}

func (s *ConnectServer) UpdateCompanyProfile(
	ctx context.Context, req *atsv1.UpdateCompanyProfileRequest,
) (*atsv1.UpdateCompanyProfileResponse, error) {
	p, err := s.svc.UpdateCompanyProfile(ctx, business.CompanyProfileInput{
		Name: req.GetName(), LogoURL: req.GetLogoUrl(), Description: req.GetDescription(),
		Website: req.GetWebsite(), Industry: req.GetIndustry(), Country: req.GetCountry(), City: req.GetCity(),
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.UpdateCompanyProfileResponse{Company: companyProfileProto(p)}, nil
}

func (s *ConnectServer) UploadCompanyLogo(
	ctx context.Context, req *atsv1.UploadCompanyLogoRequest,
) (*atsv1.UploadCompanyLogoResponse, error) {
	p, err := s.svc.UploadCompanyLogo(ctx, req.GetData())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.UploadCompanyLogoResponse{Company: companyProfileProto(p)}, nil
}

func slotsProto(slots []models.Slot) []*atsv1.Slot {
	out := make([]*atsv1.Slot, 0, len(slots))
	for _, sl := range slots {
		out = append(out, &atsv1.Slot{Start: fmtTime(sl.Start), End: fmtTime(sl.End)})
	}
	return out
}

func (s *ConnectServer) ListMyInterviews(ctx context.Context, req *atsv1.ListMyInterviewsRequest) (*atsv1.ListMyInterviewsResponse, error) {
	rows, err := s.svc.MyInterviews(ctx, req.GetApplicationId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	out := make([]*atsv1.Interview, 0, len(rows))
	for _, iv := range rows {
		out = append(out, interviewProto(iv))
	}
	return &atsv1.ListMyInterviewsResponse{Interviews: out}, nil
}

func (s *ConnectServer) ListMyInterviewSlots(ctx context.Context, req *atsv1.ListMyInterviewSlotsRequest) (*atsv1.ListMyInterviewSlotsResponse, error) {
	slots, err := s.svc.MyInterviewSlots(ctx, req.GetApplicationId(), req.GetInterviewId())
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.ListMyInterviewSlotsResponse{Slots: slotsProto(slots)}, nil
}

func (s *ConnectServer) BookMyInterview(ctx context.Context, req *atsv1.BookMyInterviewRequest) (*atsv1.BookMyInterviewResponse, error) {
	start, err := parseTime(req.GetStart())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	end, err := parseTime(req.GetEnd())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	iv, err := s.svc.BookMyInterview(ctx, req.GetApplicationId(), business.BookInterviewInput{
		InterviewID: req.GetInterviewId(), Start: start, End: end,
	})
	if err != nil {
		return nil, mapConnectErr(ctx, err)
	}
	return &atsv1.BookMyInterviewResponse{Interview: interviewProto(iv)}, nil
}
