package tests

import (
	"fmt"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// An employer sees the portfolio of a candidate who applied to their job;
// another employer, a candidate, and a recruiter-added profile without
// consent do not.
func (s *ConnectSuite) TestGetApplicantPortfolio_OnlyForTheEmployerAppliedTo() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	emp := s.devClient(ctx, deps, "t-emp-"+util.IDString(), "ws", "rec-1")
	job, err := emp.CreateJob(t.Context(), &atsv1.CreateJobRequest{Title: "Cook", EmployerName: "Mama Pima Hotel"})
	require.NoError(t, err)
	_, err = emp.PublishJob(t.Context(), &atsv1.PublishJobRequest{Id: job.GetJob().GetId()})
	require.NoError(t, err)

	seeker := "seeker-" + util.IDString()
	deps.Portfolios.Set(seeker, &models.Portfolio{
		Photos: []models.PortfolioPhoto{{ID: "ph1", Caption: "Pilau for 40", URL: "https://api.example/p/ph1/full?sig=x", ThumbURL: "https://api.example/p/ph1/thumb?sig=x", Width: 1600, Height: 1200}},
		Work:   []models.PortfolioWork{{Title: "Cook", Where: "Hotel Kisumu", When: "2019–2022"}},
		Links:  []models.PortfolioLink{{URL: "https://facebook.com/chef", Label: "My page"}},
	})
	cand := s.devClient(ctx, deps, "stawicv-tenant", "stawicv-partition", seeker)
	applied, err := cand.ApplyToJob(t.Context(), &atsv1.ApplyToJobRequest{JobId: job.GetJob().GetId(), Consent: true})
	require.NoError(t, err)
	appID := applied.GetApplication().GetId()

	got, err := emp.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: appID})
	require.NoError(t, err)
	require.Len(t, got.GetPhotos(), 1)
	require.Equal(t, "Pilau for 40", got.GetPhotos()[0].GetCaption())
	require.Equal(t, "https://api.example/p/ph1/thumb?sig=x", got.GetPhotos()[0].GetThumbUrl())
	require.Equal(t, "Hotel Kisumu", got.GetWork()[0].GetWhere())
	require.Equal(t, "https://facebook.com/chef", got.GetLinks()[0].GetUrl())
	require.Equal(t, []string{seeker}, deps.Portfolios.Asked, "matching was asked for the applicant only")

	other := s.devClient(ctx, deps, "t-other-"+util.IDString(), "ws", "rec-9")
	_, err = other.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: appID})
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "another employer cannot read it")

	_, err = cand.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: appID})
	require.Error(t, err, "a candidate has no employer permission")
	require.Len(t, deps.Portfolios.Asked, 1, "refused calls never reach matching")

	// A profile a recruiter typed in has not shared anything.
	manual, err := emp.CreateApplication(t.Context(), &atsv1.CreateApplicationRequest{
		JobId: job.GetJob().GetId(), ProfileId: "typed-in-" + util.IDString(), Source: models.SourceManual,
	})
	require.NoError(t, err)
	_, err = emp.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: manual.GetApplication().GetId()})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	// Matching down: UNAVAILABLE, without its error text.
	deps.Portfolios.Failed = fmt.Errorf("%w: matching: dial tcp 10.0.0.7:80", models.ErrUnavailable)
	_, err = emp.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: appID})
	require.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	require.NotContains(t, err.Error(), "10.0.0.7")
}

// Sharing stops when the application is rejected or withdrawn, and a
// candidate added from the talent pool (who did not apply) shares no photos
// until they apply themselves.
func (s *ConnectSuite) TestGetApplicantPortfolio_StopsWhenSharingStops() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	emp := s.devClient(ctx, deps, "t-emp-"+util.IDString(), "ws", "rec-1")
	job, err := emp.CreateJob(t.Context(), &atsv1.CreateJobRequest{Title: "Mason", Status: models.JobStatusOpen})
	require.NoError(t, err)
	_, err = emp.PublishJob(t.Context(), &atsv1.PublishJobRequest{Id: job.GetJob().GetId()})
	require.NoError(t, err)

	cand := s.devClient(ctx, deps, "stawicv-tenant", "stawicv-partition", "seeker-"+util.IDString())
	applied, err := cand.ApplyToJob(t.Context(), &atsv1.ApplyToJobRequest{JobId: job.GetJob().GetId(), Consent: true})
	require.NoError(t, err)
	appID := applied.GetApplication().GetId()
	_, err = emp.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: appID})
	require.NoError(t, err)
	_, err = emp.AdvanceApplication(t.Context(), &atsv1.AdvanceApplicationRequest{Id: appID, ToStage: models.StageRejected})
	require.NoError(t, err)
	_, err = emp.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: appID})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "a rejected application no longer shares")

	talent := "talent-" + util.IDString()
	deps.Talent.Consent(talent)
	added, err := emp.AddTalent(t.Context(), &atsv1.AddTalentRequest{JobId: job.GetJob().GetId(), Hit: &atsv1.TalentHit{ProfileId: talent}})
	require.NoError(t, err)
	talentApp := added.GetApplication().GetId()
	_, err = emp.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: talentApp})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "discoverable is not applying")

	// The talent applies: the same application now shares.
	talentClient := s.devClient(ctx, deps, "stawicv-tenant", "stawicv-partition", talent)
	_, err = talentClient.ApplyToJob(t.Context(), &atsv1.ApplyToJobRequest{JobId: job.GetJob().GetId(), Consent: true})
	require.NoError(t, err)
	_, err = emp.GetApplicantPortfolio(t.Context(), &atsv1.GetApplicantPortfolioRequest{ApplicationId: talentApp})
	require.NoError(t, err)
}
