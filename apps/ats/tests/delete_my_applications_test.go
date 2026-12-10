package tests

import (
	"context"
	"strings"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// A candidate who deletes their account: every application of theirs, at
// every employer and in every state, keeps nothing about them, an open one
// is withdrawn, open interviews are canceled, and employers see
// "Applicant deleted their account". Other candidates are untouched. Over
// Connect, against Postgres under the fail-closed RLS policy.
func (s *WorkspaceSuite) TestDeleteMyApplications_AnonymisesAtEveryEmployer() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	seeker, other := "seek-"+util.IDString(), "other-"+util.IDString()

	type employer struct {
		ctx context.Context
		job *models.Job
	}
	newEmployer := func(name string) employer {
		owner := "emp-" + util.IDString()
		ws, _, err := deps.Svc.CreateWorkspace(CandidateContext(ctx, owner), name)
		require.NoError(t, err)
		emp := ClaimsContext(ctx, ws.DataTenantID, ws.DataPartitionID, owner)
		_, err = deps.Svc.SetAvailability(emp, business.SetAvailabilityInput{Timezone: "UTC", Rules: everyDay()})
		require.NoError(t, err)
		j, err := deps.Svc.CreateJob(emp, business.CreateJobInput{Title: "Role at " + name})
		require.NoError(t, err)
		_, err = deps.Svc.PublishJob(emp, j.ID)
		require.NoError(t, err)
		return employer{ctx: emp, job: j}
	}
	apply := func(e employer, who, note string) *models.Application {
		a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, who), business.ApplyInput{JobID: e.job.ID, Consent: true, CoverNote: note})
		require.NoError(t, err)
		return a
	}
	advance := func(e employer, appID string, stages ...string) {
		for _, st := range stages {
			_, err := deps.Svc.Advance(e.ctx, appID, st, "")
			require.NoError(t, err)
		}
	}

	alpha, beta := newEmployer("Alpha Co"), newEmployer("Beta Co")
	// Alpha: an open application at interview with a proposed interview.
	open := apply(alpha, seeker, "I cook for 40 people daily")
	advance(alpha, open.ID, models.StageScreen, models.StageInterview)
	_, err := deps.Svc.Advance(alpha.ctx, open.ID, models.StageOffer, "Lives in Kibera, asked for 30k")
	require.NoError(t, err)
	db := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName).DB(repository.SystemScope(ctx, "test"), false)
	// A stored apply reply (idempotency) holds the application and its note.
	stored := &models.IdempotencyRecord{Key: "k-" + open.ID, Route: "ApplyToJob",
		Response: `{"application":{"id":"` + open.ID + `","coverNote":"I cook for 40 people daily"}}`}
	stored.TenantID, stored.PartitionID = "stawicv-tenant", "stawicv-partition"
	require.NoError(t, db.Create(stored).Error)
	iv, err := deps.Svc.ProposeInterview(alpha.ctx, business.ProposeInterviewInput{ApplicationID: open.ID, DurationMin: 30})
	require.NoError(t, err)
	// Beta: a hired application (kept as hired, anonymised).
	hired := apply(beta, seeker, "Night watchman, 6 years")
	advance(beta, hired.ID, models.StageScreen, models.StageInterview)
	_, _, err = deps.Svc.Hire(beta.ctx, hired.ID)
	require.NoError(t, err)
	// Alpha: another candidate's application.
	theirs := apply(alpha, other, "Someone else")

	var before int64
	require.NoError(t, db.Model(&models.OutboxMessage{}).Where("payload_json LIKE ?", "%"+open.ID+"%").Count(&before).Error)
	require.Positive(t, before, "the application's messages exist before the delete")
	var otherBefore int64
	require.NoError(t, db.Model(&models.OutboxMessage{}).Where("payload_json LIKE ?", "%"+theirs.ID+"%").Count(&otherBefore).Error)

	res, err := srv.as(seeker, "").DeleteMyApplications(ctx, &atsv1.DeleteMyApplicationsRequest{})
	require.NoError(t, err)
	require.Equal(t, int32(2), res.GetApplications())
	require.Equal(t, int32(1), res.GetInterviewsCanceled())

	byID := func(e employer) map[string]*models.Application {
		apps, _, err := deps.Svc.ListApplications(e.ctx, e.job.ID, "", 0, "")
		require.NoError(t, err)
		out := map[string]*models.Application{}
		for _, a := range apps {
			out[a.ID] = a
		}
		return out
	}
	requireAnonymised := func(a *models.Application) {
		t.Helper()
		require.NotNil(t, a.ApplicantDeletedAt)
		require.Equal(t, models.DeletedApplicantPrefix+a.ID, a.ProfileID)
		require.Empty(t, a.CoverNote)
		require.Empty(t, a.ConsentText)
		require.Empty(t, a.Summary)
		require.Empty(t, a.CandidateID)
		require.Zero(t, a.Score)
	}

	gotAlpha := byID(alpha)
	requireAnonymised(gotAlpha[open.ID])
	require.Equal(t, models.AppStatusWithdrawn, gotAlpha[open.ID].Status)
	require.Equal(t, models.StageWithdrawn, gotAlpha[open.ID].Stage)
	require.Equal(t, other, gotAlpha[theirs.ID].ProfileID, "another candidate is untouched")
	require.Equal(t, "Someone else", gotAlpha[theirs.ID].CoverNote)
	require.Nil(t, gotAlpha[theirs.ID].ApplicantDeletedAt)

	gotBeta := byID(beta)
	requireAnonymised(gotBeta[hired.ID])
	require.Equal(t, models.AppStatusHired, gotBeta[hired.ID].Status, "a hire stays a hire")

	// The interview is canceled.
	ivs, err := deps.Svc.ListInterviews(alpha.ctx, open.ID)
	require.NoError(t, err)
	require.Len(t, ivs, 1)
	require.Equal(t, iv.ID, ivs[0].ID)
	require.Equal(t, models.InterviewCanceled, ivs[0].Status)

	// The employer's API view says so, with nothing personal on it.
	wire := appDTOFromEmployer(t, deps, alpha.ctx, alpha.job.ID, open.ID)
	require.True(t, wire.ApplicantDeleted)
	require.True(t, strings.HasPrefix(wire.ProfileID, models.DeletedApplicantPrefix))

	// Nothing of the candidate's is listed any more, and a second call
	// finds nothing to do.
	mine, err := srv.as(seeker, "").ListMyApplications(ctx, &atsv1.ListMyApplicationsRequest{})
	require.NoError(t, err)
	require.Empty(t, mine.GetApplications())
	again, err := srv.as(seeker, "").DeleteMyApplications(ctx, &atsv1.DeleteMyApplicationsRequest{})
	require.NoError(t, err)
	require.Zero(t, again.GetApplications())
	require.Zero(t, again.GetInterviewsCanceled())

	// Nothing about the person is left behind the employer's view either.
	var notes []string
	require.NoError(t, db.Model(&models.StageEvent{}).Where("application_id = ? AND note <> ''", open.ID).Pluck("note", &notes).Error)
	require.Equal(t, []string{"Applicant deleted their account"}, notes)
	var actors int64
	require.NoError(t, db.Model(&models.StageEvent{}).Where("actor_profile_id = ?", seeker).Count(&actors).Error)
	require.Zero(t, actors)
	var replies, messages int64
	require.NoError(t, db.Unscoped().Model(&models.IdempotencyRecord{}).Where("response LIKE ?", "%"+open.ID+"%").Count(&replies).Error)
	require.Zero(t, replies)
	require.NoError(t, db.Unscoped().Model(&models.OutboxMessage{}).Where("payload_json LIKE ?", "%"+open.ID+"%").Count(&messages).Error)
	require.Zero(t, messages)
	var otherAfter int64
	require.NoError(t, db.Model(&models.OutboxMessage{}).Where("payload_json LIKE ?", "%"+theirs.ID+"%").Count(&otherAfter).Error)
	require.Equal(t, otherBefore, otherAfter, "another candidate's messages are kept")
	var accessed int64
	require.NoError(t, db.Model(&models.StageEvent{}).Where("application_id = ? AND access_id <> ''", open.ID).Count(&accessed).Error)
	require.Zero(t, accessed)
	var hire models.HireOutcome
	require.NoError(t, db.Where("application_id = ?", hired.ID).First(&hire).Error)
	require.Equal(t, models.DeletedApplicantPrefix+hired.ID, hire.ProfileID)
	require.Nil(t, gotAlpha[open.ID].ConsentAt)

	// The other candidate still sees their application.
	theirsNow, err := srv.as(other, "").ListMyApplications(ctx, &atsv1.ListMyApplicationsRequest{})
	require.NoError(t, err)
	require.Len(t, theirsNow.GetApplications(), 1)
}

// appDTOFromEmployer is the employer's API view of one application.
func appDTOFromEmployer(t require.TestingT, deps *Deps, emp context.Context, jobID, appID string) models.ApplicationDTO {
	apps, _, err := deps.Svc.ListApplications(emp, jobID, "", 0, "")
	require.NoError(t, err)
	for _, a := range apps {
		if a.ID == appID {
			return models.ApplicationToDTO(a)
		}
	}
	require.FailNow(t, "application not listed", appID)
	return models.ApplicationToDTO(nil)
}
