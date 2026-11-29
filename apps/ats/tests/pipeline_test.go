package tests

import (
	"context"
	"errors"
	"fmt"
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
)

// PipelineSuite covers the employer pipeline and the candidate apply path
// against Postgres under the fail-closed RLS policy (ModeHybrid).
type PipelineSuite struct {
	ATSBaseTestSuite
}

func TestPipelineSuite(t *testing.T) {
	suite.Run(t, new(PipelineSuite))
}

type employer struct {
	ctx context.Context
	job *models.Job
}

// listedJob creates and publishes a job in a fresh employer workspace.
func (s *PipelineSuite) listedJob(ctx context.Context, deps *Deps, title string) employer {
	t := s.T()
	rec := ClaimsContext(ctx, "emp-"+util.IDString(), "ws-1", "recruiter-"+util.IDString())
	j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: title, Description: "Go and Postgres", EmployerName: "Acme"})
	require.NoError(t, err)
	j, err = deps.Svc.PublishJob(rec, j.ID)
	require.NoError(t, err)
	return employer{ctx: rec, job: j}
}

// H11 regression: the unique index covered (job, profile, status), so a
// second rejection of the same profile failed with 23505 (CodeInternal).
func (s *PipelineSuite) TestReapplyAfterRejection_RepeatsAsOftenAsNeeded() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Backend")
	for round := range 3 {
		a, err := deps.Svc.CreateApplication(emp.ctx, business.CreateApplicationInput{JobID: emp.job.ID, ProfileID: "cand-1"})
		require.NoError(t, err, "round %d", round)
		_, err = deps.Svc.CreateApplication(emp.ctx, business.CreateApplicationInput{JobID: emp.job.ID, ProfileID: "cand-1"})
		require.ErrorIs(t, err, models.ErrConflict, "one active application per profile and job")
		_, err = deps.Svc.Advance(emp.ctx, a.ID, models.StageRejected, "not now")
		require.NoError(t, err, "round %d", round)
	}
	apps, _, err := deps.Svc.ListApplications(emp.ctx, emp.job.ID, "", 0, "")
	require.NoError(t, err)
	require.Len(t, apps, 3, "the rejected applications stay as history")
}

func (s *PipelineSuite) TestApplyToJob_CandidateAppliesAcrossTenants() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Platform engineer")
	cand := CandidateContext(ctx, "seeker-"+util.IDString())

	_, _, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID})
	require.ErrorIs(t, err, models.ErrInvalid, "consent is required")

	a, created, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true, CoverNote: "Hello"})
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, emp.job.TenantID, a.TenantID, "the application lives in the employer's workspace")
	require.Equal(t, models.SourceApplyForm, a.Source)
	require.NotNil(t, a.ConsentAt)
	require.Equal(t, business.ConsentStatementV1, a.ConsentText)

	again, created, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
	require.NoError(t, err)
	require.False(t, created, "applying again returns the active application")
	require.Equal(t, a.ID, again.ID)

	pipeline, _, err := deps.Svc.ListApplications(emp.ctx, emp.job.ID, "", 0, "")
	require.NoError(t, err)
	require.Len(t, pipeline, 1)
	require.Equal(t, "Hello", pipeline[0].CoverNote)

	mine, _, err := deps.Svc.MyApplications(cand, 0, "")
	require.NoError(t, err)
	require.Len(t, mine, 1)
	require.Equal(t, "Acme", mine[0].EmployerName)

	// The employer's received email is recorded in the employer partition.
	s.requireOutboxRow(ctx, deps, "application."+business.ApplicationReceived+":"+a.ID)

	// Rejected, the candidate is told, and can apply again.
	_, err = deps.Svc.Advance(emp.ctx, a.ID, models.StageRejected, "")
	require.NoError(t, err)
	s.requireOutboxRow(ctx, deps, "application."+business.ApplicationRejected+":"+a.ID)
	b, created, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
	require.NoError(t, err)
	require.True(t, created)
	require.NotEqual(t, a.ID, b.ID)
}

func (s *PipelineSuite) TestApplyToJob_OnlyListedJobs() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	cand := CandidateContext(ctx, "seeker-"+util.IDString())
	emp := s.listedJob(ctx, deps, "Listed")

	draft, err := deps.Svc.CreateJob(emp.ctx, business.CreateJobInput{Title: "Draft"})
	require.NoError(t, err)
	_, _, err = deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: draft.ID, Consent: true})
	require.ErrorIs(t, err, models.ErrNotFound, "a private job is not open for applications")

	_, err = deps.Svc.UnpublishJob(emp.ctx, emp.job.ID)
	require.NoError(t, err)
	_, _, err = deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
	require.ErrorIs(t, err, models.ErrNotFound, "an unlisted job takes no applications")

	_, err = deps.Svc.PublishJob(emp.ctx, emp.job.ID)
	require.NoError(t, err)
	_, err = deps.Svc.CloseJob(emp.ctx, emp.job.ID)
	require.NoError(t, err)
	_, _, err = deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
	require.ErrorIs(t, err, models.ErrNotFound, "a closed job takes no applications")
}

func (s *PipelineSuite) TestApplyToJob_ConcurrentAppliesMakeOneApplication() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Race")
	cand := CandidateContext(ctx, "seeker-"+util.IDString())

	const callers = 8
	ids := make([]string, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			a, _, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
			errs[i] = err
			if a != nil {
				ids[i] = a.ID
			}
		}()
	}
	close(start)
	wg.Wait()
	for i := range callers {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
}

func (s *PipelineSuite) TestApplyToJob_RateLimited() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	cand := CandidateContext(ctx, "seeker-"+util.IDString())
	for i := range business.ApplyRateLimit {
		emp := s.listedJob(ctx, deps, fmt.Sprintf("Job %d", i))
		_, _, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
		require.NoError(t, err)
	}
	emp := s.listedJob(ctx, deps, "One too many")
	_, _, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
	require.ErrorIs(t, err, models.ErrRateLimited)
}

// Advance was read-modify-write without a version check: two concurrent
// advances both "won". Now one wins and the other gets ErrConflict.
func (s *PipelineSuite) TestAdvance_ConcurrentAdvancesDoNotLoseUpdates() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Concurrency")
	a, err := deps.Svc.CreateApplication(emp.ctx, business.CreateApplicationInput{JobID: emp.job.ID, ProfileID: "cand-c"})
	require.NoError(t, err)

	targets := []string{models.StageScreen, models.StageRejected, models.StageScreen, models.StageRejected}
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, to := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = deps.Svc.Advance(emp.ctx, a.ID, to, "")
		}()
	}
	close(start)
	wg.Wait()
	wins := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, models.ErrConflict), errors.Is(err, models.ErrInvalid):
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	require.GreaterOrEqual(t, wins, 1)

	// No lost update: every applied advance started from the stage the
	// previous one left (a chain), there is one history row per applied
	// advance, and the stored stage is the chain's end. A read-modify-write
	// without the version check let two advances start from "applied".
	got, err := deps.Svc.GetApplication(emp.ctx, a.ID)
	require.NoError(t, err)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var events []models.StageEvent
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("application_id = ?", a.ID).Order("created_at, id").Find(&events).Error)
	require.Len(t, events, wins+1, "created + one row per applied advance")
	for i := 1; i < len(events); i++ {
		require.Equal(t, events[i-1].ToStage, events[i].FromStage, "advance %d started from the previous stage", i)
	}
	require.Equal(t, got.Stage, events[len(events)-1].ToStage, "history matches the stored stage")
}

func (s *PipelineSuite) TestHire_RecordsOneOutcomeAndEmailsTheCandidate() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Hire me")
	cand := CandidateContext(ctx, "seeker-"+util.IDString())
	a, _, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true})
	require.NoError(t, err)
	for _, st := range []string{models.StageScreen, models.StageInterview} {
		_, err = deps.Svc.Advance(emp.ctx, a.ID, st, "")
		require.NoError(t, err)
	}
	hired, h, err := deps.Svc.Hire(emp.ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, models.AppStatusHired, hired.Status)
	require.NotNil(t, h)
	again, h2, err := deps.Svc.Hire(emp.ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, hired.ID, again.ID)
	require.Equal(t, h.ID, h2.ID, "hiring twice records one outcome")
	s.requireOutboxRow(ctx, deps, "application."+business.ApplicationHired+":"+a.ID)
}

func (s *PipelineSuite) TestProposeInterview_ValidatesPanelAndLinks() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Panel")
	a, err := deps.Svc.CreateApplication(emp.ctx, business.CreateApplicationInput{JobID: emp.job.ID, ProfileID: "cand-p"})
	require.NoError(t, err)

	// A colleague who set availability in this workspace may sit on the panel.
	colleague := ClaimsContext(ctx, emp.job.TenantID, emp.job.PartitionID, "colleague-1")
	_, err = deps.Svc.SetAvailability(colleague, business.SetAvailabilityInput{
		Timezone: "UTC", Rules: []models.WeekRule{{Weekday: 1, Start: "09:00", End: "17:00"}},
	})
	require.NoError(t, err)
	// Another employer's interviewer may not.
	other := ClaimsContext(ctx, "emp-"+util.IDString(), "ws-1", "stranger-1")
	_, err = deps.Svc.SetAvailability(other, business.SetAvailabilityInput{
		Timezone: "UTC", Rules: []models.WeekRule{{Weekday: 1, Start: "09:00", End: "17:00"}},
	})
	require.NoError(t, err)

	self := securityProfile(emp.ctx)
	cases := []struct {
		name    string
		in      business.ProposeInterviewInput
		wantErr error
	}{
		{"caller only", business.ProposeInterviewInput{}, nil},
		{"caller and colleague", business.ProposeInterviewInput{Panel: []string{self, "colleague-1", "colleague-1"}}, nil},
		{"unknown profile", business.ProposeInterviewInput{Panel: []string{"random-profile"}}, models.ErrInvalid},
		{"another employer's interviewer", business.ProposeInterviewInput{Panel: []string{"stranger-1"}}, models.ErrInvalid},
		{"https video link", business.ProposeInterviewInput{VideoURL: "https://meet.example.com/abc"}, nil},
		{"http video link", business.ProposeInterviewInput{VideoURL: "http://meet.example.com/abc"}, models.ErrInvalid},
		{"javascript link", business.ProposeInterviewInput{VideoURL: "javascript:alert(1)"}, models.ErrInvalid},
		{"link with credentials", business.ProposeInterviewInput{VideoURL: "https://u:p@meet.example.com"}, models.ErrInvalid},
		{"location with a line break", business.ProposeInterviewInput{Location: "Room 1\r\nATTENDEE:x"}, models.ErrInvalid},
		{"plain location", business.ProposeInterviewInput{Location: "Room 1, 3rd floor"}, nil},
		{"duration too long", business.ProposeInterviewInput{DurationMin: business.MaxInterviewMin + 1}, models.ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.ApplicationID = a.ID
			iv, err := deps.Svc.ProposeInterview(emp.ctx, in)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, iv.ID)
		})
	}
}

func (s *PipelineSuite) TestListJobs_PagesNewestFirst() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	rec := ClaimsContext(ctx, "emp-"+util.IDString(), "ws-1", "recruiter-1")
	want := map[string]bool{}
	for i := range 5 {
		j, err := deps.Svc.CreateJob(rec, business.CreateJobInput{Title: fmt.Sprintf("Job %d", i)})
		require.NoError(t, err)
		want[j.ID] = true
	}
	seen := map[string]bool{}
	token := ""
	for range 10 {
		jobs, next, err := deps.Svc.ListJobs(rec, "", 2, token)
		require.NoError(t, err)
		require.LessOrEqual(t, len(jobs), 2)
		for _, j := range jobs {
			require.False(t, seen[j.ID])
			seen[j.ID] = true
		}
		if next == "" {
			break
		}
		token = next
	}
	require.Equal(t, want, seen)
	_, _, err := deps.Svc.ListJobs(rec, "", 2, "garbage")
	require.ErrorIs(t, err, models.ErrInvalid)
}

// The setup step retires the indexes AutoMigrate cannot drop: re-running
// it on a database that still has them removes them.
func (s *PipelineSuite) TestMigrate_RetiresLegacyIndexes() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	owner := s.OwnerDatastore(t, deps)
	db := owner.GetPool(ctx, datastore.DefaultPoolName).DB(repository.SystemScope(ctx, "test"), false)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX ats_app_job_profile_active ON ats_applications (job_id, profile_id, status)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX ats_idem_key ON ats_idempotency_keys (key, route)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX ats_avail_profile ON ats_availability (profile_id)`).Error)

	require.NoError(t, repository.Migrate(ctx, owner, "../migrations/0001"))
	m := db.Migrator()
	require.False(t, m.HasIndex(&models.Application{}, "ats_app_job_profile_active"))
	require.False(t, m.HasIndex(&models.IdempotencyRecord{}, "ats_idem_key"))
	require.False(t, m.HasIndex(&models.Availability{}, "ats_avail_profile"))
	require.True(t, m.HasIndex(&models.Availability{}, "ats_avail_tenant_profile"))
	require.True(t, m.HasIndex(&models.Application{}, "ats_app_active_unique"))
	require.True(t, m.HasIndex(&models.IdempotencyRecord{}, "ats_idem_tenant_key"))
}

func (s *PipelineSuite) requireOutboxRow(ctx context.Context, deps *Deps, key string) {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var n int64
	require.Eventually(t, func() bool {
		return pool.DB(repository.SystemScope(ctx, "test"), true).Model(&models.OutboxMessage{}).
			Where("idempotency_key = ?", key).Count(&n).Error == nil && n == 1
	}, 5*time.Second, 50*time.Millisecond, "outbox row %s", key)
}

func securityProfile(ctx context.Context) string {
	sc, err := business.ScopeFromContext(ctx)
	if err != nil {
		return ""
	}
	return sc.ProfileID
}

// The deterministic form of the lost update: two writers read the
// application at the same version; the second write is refused.
func (s *PipelineSuite) TestTransition_StaleCopyIsRefused() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Stale")
	a, err := deps.Svc.CreateApplication(emp.ctx, business.CreateApplicationInput{JobID: emp.job.ID, ProfileID: "cand-s"})
	require.NoError(t, err)
	sc, err := business.ScopeFromContext(emp.ctx)
	require.NoError(t, err)
	first, err := deps.Svc.Applications.GetInPartition(emp.ctx, sc.TenantID, sc.PartitionID, a.ID)
	require.NoError(t, err)
	second, err := deps.Svc.Applications.GetInPartition(emp.ctx, sc.TenantID, sc.PartitionID, a.ID)
	require.NoError(t, err)

	first.Stage = models.StageScreen
	require.NoError(t, deps.Svc.Applications.Transition(emp.ctx, first, []string{"stage"},
		&models.StageEvent{FromStage: models.StageApplied, ToStage: models.StageScreen}, nil))
	second.Stage, second.Status = models.StageRejected, models.AppStatusRejected
	err = deps.Svc.Applications.Transition(emp.ctx, second, []string{"stage", "status"},
		&models.StageEvent{FromStage: models.StageApplied, ToStage: models.StageRejected}, nil)
	require.ErrorIs(t, err, models.ErrConflict, "a write from a stale read is refused")

	got, err := deps.Svc.GetApplication(emp.ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, models.StageScreen, got.Stage)
	require.Equal(t, models.AppStatusActive, got.Status)
}

// A recruiter cannot plant an application on someone's profile and have it
// pass for theirs: it is hidden from the candidate until they apply, and
// their apply then records their own consent and note on it.
func (s *PipelineSuite) TestApplyToJob_UpgradesARecruiterAddedApplication() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	emp := s.listedJob(ctx, deps, "Planted")
	seeker := "seeker-" + util.IDString()
	cand := CandidateContext(ctx, seeker)
	planted, err := deps.Svc.CreateApplication(emp.ctx, business.CreateApplicationInput{JobID: emp.job.ID, ProfileID: seeker})
	require.NoError(t, err)

	mine, _, err := deps.Svc.MyApplications(cand, 0, "")
	require.NoError(t, err)
	require.Empty(t, mine)

	a, created, err := deps.Svc.ApplyToJob(cand, business.ApplyInput{JobID: emp.job.ID, Consent: true, CoverNote: "Mine now"})
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, planted.ID, a.ID)
	require.Equal(t, models.SourceApplyForm, a.Source)
	require.NotNil(t, a.ConsentAt)
	require.Equal(t, "Mine now", a.CoverNote)
	mine, _, err = deps.Svc.MyApplications(cand, 0, "")
	require.NoError(t, err)
	require.Len(t, mine, 1)
	s.requireOutboxRow(ctx, deps, "application."+business.ApplicationReceived+":"+a.ID)
}
