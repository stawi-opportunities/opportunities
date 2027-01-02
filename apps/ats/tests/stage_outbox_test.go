package tests

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// StageOutboxSuite covers the transactional outbox written by
// applicationRepository.Transition for seeker-visible stage changes.
type StageOutboxSuite struct {
	ATSBaseTestSuite
}

func TestStageOutboxSuite(t *testing.T) {
	suite.Run(t, new(StageOutboxSuite))
}

func (s *StageOutboxSuite) newEmployerJob(ctx context.Context, deps *Deps, title string) (context.Context, *models.Job) {
	t := s.T()
	rec := ClaimsContext(ctx, "emp-"+util.IDString(), "ws-1", "recruiter-"+util.IDString())
	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{
		Title: title, Description: "Go and Postgres", EmployerName: "Acme",
	})
	require.NoError(t, err)
	j, err = deps.Svc.PublishJob(rec, j.ID)
	require.NoError(t, err)
	return rec, j
}

func (s *StageOutboxSuite) rowsFor(ctx context.Context, deps *Deps, applicationID string) []models.ApplicationStageOutbox {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.ApplicationStageOutbox
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).
		Where("application_id = ?", applicationID).
		Order("revision ASC").Find(&rows).Error)
	return rows
}

func (s *StageOutboxSuite) decodePayload(row models.ApplicationStageOutbox) map[string]any {
	t := s.T()
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.PayloadJSON), &payload))
	return payload
}

func (s *StageOutboxSuite) assertSeekerVisiblePayload(row models.ApplicationStageOutbox, payload map[string]any) {
	t := s.T()
	require.Len(t, payload, 10, "outbox payload must carry only seeker-visible fields")
	for _, field := range []string{
		"event_id", "tenant_id", "partition_id", "application_id",
		"profile_id", "job_id", "from_stage", "to_stage", "revision", "occurred_at",
	} {
		require.Contains(t, payload, field)
	}
	require.Equal(t, row.ID, payload["event_id"])
	require.Equal(t, row.Revision, int64(payload["revision"].(float64)))
	occurred, ok := payload["occurred_at"].(string)
	require.True(t, ok)
	_, err := time.Parse(time.RFC3339Nano, occurred)
	require.NoError(t, err)
	require.Equal(t, models.OutboxPending, row.Status)
}

func (s *StageOutboxSuite) TestTransition_EnqueuesSeekerVisibleStageChangesIncludingHire() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	rec, j := s.newEmployerJob(ctx, deps, "Platform engineer")
	seeker := "seeker-" + util.IDString()

	a, created, err := deps.Svc.ApplyToJob(CandidateContext(ctx, seeker), business.ApplyInput{
		JobID: j.ID, Consent: true, CoverNote: "private cover note",
	})
	require.NoError(t, err)
	require.True(t, created)
	require.Empty(t, s.rowsFor(ctx, deps, a.ID), "creating the application is not a Transition stage change")

	_, err = deps.Svc.Advance(rec, a.ID, models.StageScreen, "employer private screen note")
	require.NoError(t, err)
	_, err = deps.Svc.Advance(rec, a.ID, models.StageInterview, "employer private interview note")
	require.NoError(t, err)
	hired, _, err := deps.Svc.Hire(rec, a.ID)
	require.NoError(t, err)
	require.Equal(t, models.AppStatusHired, hired.Status)

	rows := s.rowsFor(ctx, deps, a.ID)
	require.Len(t, rows, 4, "screen, interview, auto-offer and hire each enqueue one row")
	wantTransitions := [][2]string{
		{models.StageApplied, models.StageScreen},
		{models.StageScreen, models.StageInterview},
		{models.StageInterview, models.StageOffer},
		{models.StageOffer, models.StageHired},
	}
	for i, row := range rows {
		require.Equal(t, int64(i+1), row.Revision)
		require.Equal(t, "application.stage:"+a.ID+":"+strconv.Itoa(i+1), row.IdempotencyKey)
		require.NotContains(t, row.PayloadJSON, "private")
		require.NotContains(t, row.PayloadJSON, "employer private")
		require.NotContains(t, row.PayloadJSON, "recruiter")
		payload := s.decodePayload(row)
		s.assertSeekerVisiblePayload(row, payload)
		require.Equal(t, j.TenantID, payload["tenant_id"])
		require.Equal(t, j.PartitionID, payload["partition_id"])
		require.Equal(t, a.ID, payload["application_id"])
		require.Equal(t, seeker, payload["profile_id"])
		require.Equal(t, j.ID, payload["job_id"])
		require.Equal(t, wantTransitions[i][0], payload["from_stage"])
		require.Equal(t, wantTransitions[i][1], payload["to_stage"])
	}
	got, err := deps.Svc.GetApplication(rec, a.ID)
	require.NoError(t, err)
	require.Equal(t, int64(4), got.StageRevision)
}

func (s *StageOutboxSuite) TestTransition_EnqueuesOnlyAppliedOrConsentedApplications() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec, j := s.newEmployerJob(ctx, deps, "Backend engineer")

	// A profile the employer added by hand has no consent: no stream event.
	manual, err := deps.Svc.CreateApplication(rec, business.CreateApplicationInput{
		JobID: j.ID, ProfileID: "manual-" + util.IDString(),
		Summary: "private summary", Score: 88,
	})
	require.NoError(t, err)
	_, err = deps.Svc.Advance(rec, manual.ID, models.StageScreen, "private employer note")
	require.NoError(t, err)
	require.Empty(t, s.rowsFor(ctx, deps, manual.ID), "a typed-in profile is not enqueued")

	// A candidate who consented to discovery is enqueued.
	consentAt := time.Now().UTC()
	talent, err := deps.Svc.CreateApplication(rec, business.CreateApplicationInput{
		JobID: j.ID, ProfileID: "talent-" + util.IDString(),
		Source: models.SourceStawiMatch, Summary: "private summary", Score: 77,
		ConsentAt: &consentAt, ConsentText: "opt in",
	})
	require.NoError(t, err)
	_, err = deps.Svc.Advance(rec, talent.ID, models.StageScreen, "private employer note")
	require.NoError(t, err)
	rows := s.rowsFor(ctx, deps, talent.ID)
	require.Len(t, rows, 1)
	for _, secret := range []string{"private summary", "private employer note", "opt in"} {
		require.False(t, strings.Contains(rows[0].PayloadJSON, secret), "payload leaked %q", secret)
	}
	s.assertSeekerVisiblePayload(rows[0], s.decodePayload(rows[0]))
}

func (s *StageOutboxSuite) TestDeleteMyApplications_RemovesStageOutboxRows() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec, j := s.newEmployerJob(ctx, deps, "Support engineer")

	candA, candB := "seek-a-"+util.IDString(), "seek-b-"+util.IDString()
	a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, candA), business.ApplyInput{JobID: j.ID, Consent: true})
	require.NoError(t, err)
	b, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, candB), business.ApplyInput{JobID: j.ID, Consent: true})
	require.NoError(t, err)
	for _, id := range []string{a.ID, b.ID} {
		_, err = deps.Svc.Advance(rec, id, models.StageScreen, "")
		require.NoError(t, err)
	}
	require.Len(t, s.rowsFor(ctx, deps, a.ID), 1)
	require.Len(t, s.rowsFor(ctx, deps, b.ID), 1)

	res, err := deps.Svc.DeleteMyApplications(CandidateContext(ctx, candA))
	require.NoError(t, err)
	require.Equal(t, int64(1), res.Applications)
	require.Empty(t, s.rowsFor(ctx, deps, a.ID), "erased candidate's stage outbox rows are removed")
	require.Len(t, s.rowsFor(ctx, deps, b.ID), 1, "another candidate's rows are kept")
}
