package tests

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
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
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

type StageOutboxStreamSuite struct {
	ATSBaseTestSuite
}

func TestStageOutboxStreamSuite(t *testing.T) {
	suite.Run(t, new(StageOutboxStreamSuite))
}

type stageCapturePublisher struct {
	mu            sync.Mutex
	calls         int
	published     [][]byte
	failRemaining int
	failErr       error
	permanentErr  error
}

func (p *stageCapturePublisher) PublishApplicationStage(_ context.Context, body []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.failRemaining > 0 {
		p.failRemaining--
		return p.failErr
	}
	if p.permanentErr != nil {
		return p.permanentErr
	}
	p.published = append(p.published, append([]byte(nil), body...))
	return nil
}

func (p *stageCapturePublisher) snapshot() (int, [][]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, append([][]byte(nil), p.published...)
}

func (s *StageOutboxStreamSuite) newJob(ctx context.Context, deps *Deps, title string) (context.Context, *models.Job) {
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

func (s *StageOutboxStreamSuite) stageOutboxRepo(ctx context.Context, deps *Deps) repository.ApplicationStageOutboxRepository {
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	return repository.NewApplicationStageOutboxRepository(ctx, pool, deps.Frame.WorkManager())
}

func (s *StageOutboxStreamSuite) stageRows(ctx context.Context, deps *Deps, applicationID string) []models.ApplicationStageOutbox {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.ApplicationStageOutbox
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).
		Where("application_id = ?", applicationID).
		Order("revision ASC").Find(&rows).Error)
	return rows
}

func (s *StageOutboxStreamSuite) runWorker(worker *business.OutboxWorker) {
	ctx, cancel := context.WithCancel(context.Background())
	s.T().Cleanup(cancel)
	go worker.Run(ctx)
}

func (s *StageOutboxStreamSuite) TestOutboxWorker_PublishesEachStageRevisionOnce() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	rec, j := s.newJob(ctx, deps, "Platform engineer")
	seeker := "seeker-" + util.IDString()
	a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, seeker), business.ApplyInput{JobID: j.ID, Consent: true})
	require.NoError(t, err)
	_, err = deps.Svc.Advance(rec, a.ID, models.StageScreen, "internal note")
	require.NoError(t, err)
	_, err = deps.Svc.Advance(rec, a.ID, models.StageInterview, "another internal note")
	require.NoError(t, err)

	repo := s.stageOutboxRepo(ctx, deps)
	pub := &stageCapturePublisher{}
	worker := &business.OutboxWorker{
		StageOutbox: repo, Stages: pub,
		Interval: 5 * time.Millisecond, RetryBase: time.Millisecond, Batch: 10,
	}
	s.runWorker(worker)

	require.Eventually(t, func() bool {
		rows := s.stageRows(ctx, deps, a.ID)
		if len(rows) != 2 {
			return false
		}
		for _, row := range rows {
			if row.Status != models.OutboxSent {
				return false
			}
		}
		return true
	}, 5*time.Second, 10*time.Millisecond, "both stage outbox rows are published and marked sent")

	rows := s.stageRows(ctx, deps, a.ID)
	require.Len(t, rows, 2)
	wantStages := []string{models.StageScreen, models.StageInterview}
	for i, row := range rows {
		require.Equal(t, int64(i+1), row.Revision)
		require.Equal(t, 1, row.Attempts)
		require.Equal(t, "application.stage:"+a.ID+":"+[]string{"1", "2"}[i], row.IdempotencyKey)
		var ev eventsv1.ApplicationStageChangedV1
		require.NoError(t, json.Unmarshal([]byte(row.PayloadJSON), &ev))
		require.Equal(t, row.ID, ev.EventID)
		require.Equal(t, row.Revision, ev.Revision)
		require.Equal(t, j.TenantID, ev.TenantID)
		require.Equal(t, j.PartitionID, ev.PartitionID)
		require.Equal(t, a.ID, ev.ApplicationID)
		require.Equal(t, seeker, ev.ProfileID)
		require.Equal(t, j.ID, ev.JobID)
		require.Equal(t, wantStages[i], ev.ToStage)
		require.NotContains(t, row.PayloadJSON, "internal note")
	}

	calls, published := pub.snapshot()
	require.Len(t, published, 2, "each revision is published exactly once")
	require.Equal(t, 2, calls)
	seen := map[string]bool{}
	for _, body := range published {
		var ev eventsv1.ApplicationStageChangedV1
		require.NoError(t, json.Unmarshal(body, &ev))
		seen[ev.EventID] = true
	}
	require.Equal(t, map[string]bool{rows[0].ID: true, rows[1].ID: true}, seen)

	// Later drain ticks find no deliverable rows and never republish.
	time.Sleep(40 * time.Millisecond)
	callsAfter, publishedAfter := pub.snapshot()
	require.Equal(t, calls, callsAfter)
	require.Len(t, publishedAfter, 2)
}

func (s *StageOutboxStreamSuite) TestOutboxWorker_RetriesFailedPublishThenSucceeds() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec, j := s.newJob(ctx, deps, "Support engineer")
	a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, "seeker-"+util.IDString()), business.ApplyInput{JobID: j.ID, Consent: true})
	require.NoError(t, err)
	_, err = deps.Svc.Advance(rec, a.ID, models.StageScreen, "")
	require.NoError(t, err)

	repo := s.stageOutboxRepo(ctx, deps)
	pub := &stageCapturePublisher{failRemaining: 2, failErr: errors.New("queue down")}
	worker := &business.OutboxWorker{
		StageOutbox: repo, Stages: pub,
		Interval: 5 * time.Millisecond, RetryBase: time.Millisecond, Batch: 10,
	}
	s.runWorker(worker)

	require.Eventually(t, func() bool {
		rows := s.stageRows(ctx, deps, a.ID)
		return len(rows) == 1 && rows[0].Status == models.OutboxSent
	}, 5*time.Second, 10*time.Millisecond)
	rows := s.stageRows(ctx, deps, a.ID)
	require.Equal(t, 3, rows[0].Attempts, "two failed publishes plus one success")
	calls, published := pub.snapshot()
	require.Equal(t, 3, calls)
	require.Len(t, published, 1)
}

func (s *StageOutboxStreamSuite) TestStageOutbox_ExpiredLeaseAtAttemptCeilingFails() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec, j := s.newJob(ctx, deps, "Backend engineer")
	a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, "seeker-"+util.IDString()), business.ApplyInput{JobID: j.ID, Consent: true})
	require.NoError(t, err)
	_, err = deps.Svc.Advance(rec, a.ID, models.StageScreen, "")
	require.NoError(t, err)

	rows := s.stageRows(ctx, deps, a.ID)
	require.Len(t, rows, 1)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	sysCtx := repository.SystemScope(ctx, "test")
	require.NoError(t, pool.DB(sysCtx, false).Table(models.ApplicationStageOutbox{}.TableName()).
		Where("id = ?", rows[0].ID).
		Updates(map[string]any{
			"status": models.OutboxSending, "attempts": 8, "claim_token": "crashed",
			"lease_until": time.Now().UTC().Add(-time.Minute),
		}).Error)

	claimed, err := s.stageOutboxRepo(ctx, deps).Claim(sysCtx, 10, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claimed, "a poison row at the attempt ceiling is not claimed again")
	got := s.stageRows(ctx, deps, a.ID)[0]
	require.Equal(t, models.OutboxFailed, got.Status)
	require.Equal(t, 8, got.Attempts)
}

func (s *StageOutboxStreamSuite) TestStageOutbox_ConcurrentClaimersLeaseEachRowOnce() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	rec, j := s.newJob(ctx, deps, "Data engineer")
	var appIDs []string
	for range 4 {
		a, _, err := deps.Svc.ApplyToJob(CandidateContext(ctx, "seeker-"+util.IDString()), business.ApplyInput{JobID: j.ID, Consent: true})
		require.NoError(t, err)
		_, err = deps.Svc.Advance(rec, a.ID, models.StageScreen, "")
		require.NoError(t, err)
		appIDs = append(appIDs, a.ID)
	}

	repo := s.stageOutboxRepo(ctx, deps)
	sysCtx := repository.SystemScope(ctx, "test")
	var wg sync.WaitGroup
	claimed := make([][]*models.ApplicationStageOutbox, 2)
	errs := make([]error, 2)
	for i := range claimed {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			claimed[i], errs[i] = repo.Claim(sysCtx, 10, time.Minute)
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	byID := map[string]int{}
	for _, batch := range claimed {
		for _, row := range batch {
			byID[row.ID]++
		}
	}
	require.Len(t, byID, 4, "all due rows are claimed")
	for id, n := range byID {
		require.Equal(t, 1, n, "row %s was claimed by both drainers", id)
	}
	for _, appID := range appIDs {
		rows := s.stageRows(ctx, deps, appID)
		require.Len(t, rows, 1)
		require.Equal(t, models.OutboxSending, rows[0].Status)
		require.Equal(t, 1, rows[0].Attempts)
		require.NotEmpty(t, rows[0].ClaimToken)
	}
}
