package business

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/pagetoken"
)

// ConsentStatementV1 is the statement a candidate accepts when applying to
// an employer's job; it is stored verbatim on the application.
const ConsentStatementV1 = "I agree to share my Stawi CV profile and CV with this employer " +
	"so they can consider me for this job and contact me about it."

// Candidate apply limits.
const (
	// ApplyRateLimit is how many jobs a candidate can apply to per
	// ApplyRateWindow, across every employer.
	ApplyRateLimit  = 20
	ApplyRateWindow = time.Hour
	maxCoverNoteLen = 4000
)

// CreateApplicationInput adds a profile to a job pipeline.
type CreateApplicationInput struct {
	JobID, ProfileID, CandidateID, Source, SourceRef, Summary string
	Score                                                     float32
	// ConsentAt and ConsentText record a candidate's consent (consented
	// talent added from matching).
	ConsentAt   *time.Time
	ConsentText string
}

// CreateApplication adds a profile to one of the partition's jobs
// (recruiter action).
func (s *Service) CreateApplication(ctx context.Context, in CreateApplicationInput) (*models.Application, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if in.JobID == "" || in.ProfileID == "" {
		return nil, fmt.Errorf("%w: job_id and profile_id required", models.ErrInvalid)
	}
	j, err := s.GetJob(ctx, in.JobID)
	if err != nil {
		return nil, err
	}
	if j.Status == models.JobStatusClosed {
		return nil, fmt.Errorf("%w: job is closed", models.ErrInvalid)
	}
	src := in.Source
	if src == "" {
		src = models.SourceManual
	}
	a := &models.Application{
		JobID: in.JobID, ProfileID: in.ProfileID, CandidateID: in.CandidateID,
		Stage: models.StageApplied, Source: src, SourceRef: in.SourceRef,
		Status: models.AppStatusActive, Summary: in.Summary, Score: in.Score,
		ConsentAt: in.ConsentAt, ConsentText: in.ConsentText,
	}
	ev := &models.StageEvent{ToStage: models.StageApplied, ActorProfileID: sc.ProfileID, Note: "created"}
	if err := s.Applications.CreateWithEvent(ctx, a, ev); err != nil {
		return nil, err
	}
	return a, nil
}

// ApplyInput is a candidate's application to a public job.
type ApplyInput struct {
	// JobID is the listing id on the public board (= the ATS job id).
	JobID string
	// Consent must be true: the candidate agrees to ConsentStatementV1.
	Consent   bool
	CoverNote string
}

// ApplyToJob is the candidate-facing apply: any signed-in Stawi CV user
// applies to a job that is open and published, in whichever employer
// partition owns it. Applying again while the application is active
// returns it (created false); a candidate can apply again after a
// rejection. Applications are rate limited per candidate.
func (s *Service) ApplyToJob(ctx context.Context, in ApplyInput) (app *models.Application, created bool, err error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, false, err
	}
	if !in.Consent {
		return nil, false, fmt.Errorf("%w: consent to share your profile with the employer is required", models.ErrInvalid)
	}
	if in.JobID == "" {
		return nil, false, fmt.Errorf("%w: job_id required", models.ErrInvalid)
	}
	if len([]rune(in.CoverNote)) > maxCoverNoteLen {
		return nil, false, fmt.Errorf("%w: cover note over %d characters", models.ErrInvalid, maxCoverNoteLen)
	}
	j, err := s.Jobs.GetListed(ctx, in.JobID)
	if err != nil {
		return nil, false, err
	}
	if j == nil {
		return nil, false, fmt.Errorf("%w: job is not open for applications", models.ErrNotFound)
	}
	if j.Origin == models.OriginPost {
		// A free post takes applications only while the catalog shows it:
		// not while held for review, nor once a moderator removed it.
		if s.Catalog == nil {
			return nil, false, fmt.Errorf("%w: applications to posts are not available", models.ErrUnavailable)
		}
		live, err := s.Catalog.ListingLive(ctx, j.ID)
		if err != nil {
			return nil, false, err
		}
		if !live {
			return nil, false, fmt.Errorf("%w: job is not open for applications", models.ErrNotFound)
		}
	}
	existing, err := s.Applications.GetActiveForCandidate(ctx, j.TenantID, j.PartitionID, j.ID, profileID)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		if existing.Source == models.SourceApplyForm {
			return existing, false, nil
		}
		// The profile is already in this pipeline without having applied
		// (a recruiter added it, or it came from talent): the candidate's
		// own application now records their consent and note on it.
		now := time.Now().UTC()
		existing.Source, existing.ConsentAt, existing.ConsentText = models.SourceApplyForm, &now, ConsentStatementV1
		existing.CoverNote = strings.TrimSpace(in.CoverNote)
		if err := s.Applications.RecordCandidateApply(ctx, existing); err != nil {
			return nil, false, err
		}
		s.notifyApplication(ctx, existing, j, ApplicationReceived)
		s.notifyPoster(ctx, existing, j)
		return existing, false, nil
	}
	recent, err := s.Applications.CountByProfileSince(ctx, profileID, time.Now().UTC().Add(-ApplyRateWindow))
	if err != nil {
		return nil, false, err
	}
	if recent >= ApplyRateLimit {
		return nil, false, fmt.Errorf("%w: at most %d applications per hour", models.ErrRateLimited, ApplyRateLimit)
	}
	now := time.Now().UTC()
	a := &models.Application{
		JobID: j.ID, ProfileID: profileID,
		Stage: models.StageApplied, Source: models.SourceApplyForm,
		Status: models.AppStatusActive, CoverNote: strings.TrimSpace(in.CoverNote),
		ConsentAt: &now, ConsentText: ConsentStatementV1,
	}
	a.TenantID, a.PartitionID = j.TenantID, j.PartitionID
	ev := &models.StageEvent{ToStage: models.StageApplied, ActorProfileID: profileID, Note: "candidate applied"}
	if err := s.Applications.CreateForCandidate(ctx, a, ev); err != nil {
		if errors.Is(err, models.ErrConflict) {
			// A concurrent apply won the race: return its application.
			if won, gerr := s.Applications.GetActiveForCandidate(ctx, j.TenantID, j.PartitionID, j.ID, profileID); gerr == nil && won != nil {
				return won, false, nil
			}
		}
		return nil, false, err
	}
	s.notifyApplication(ctx, a, j, ApplicationReceived)
	s.notifyPoster(ctx, a, j)
	return a, true, nil
}

// notifyPoster tells a free post's poster that a seeker applied (Hire
// jobs' teams see applicants in Hire). A failure is logged: the
// application stands either way.
func (s *Service) notifyPoster(ctx context.Context, a *models.Application, j *models.Job) {
	if j.Origin != models.OriginPost || s.Posts == nil {
		return
	}
	log := util.Log(ctx).WithField("application_id", a.ID).WithField("job_id", j.ID)
	p, err := s.Posts.GetByJob(ctx, repository.Partition{TenantID: j.TenantID, PartitionID: j.PartitionID}, j.ID)
	if err != nil || p == nil {
		log.WithError(err).Error("ats: post of an applied job not found; poster not told")
		return
	}
	wsID := ""
	if ws, err := s.FindPersonalWorkspace(ctx, p.PosterProfileID); err == nil && ws != nil {
		wsID = ws.ID
	}
	if err := s.Notify.EnqueueApplicantNew(ctx, p.PosterProfileID, wsID, a, j); err != nil {
		log.WithError(err).Error("ats: new-applicant notice not recorded")
	}
}

// callerProfile is the signed-in profile (candidate paths need no tenancy).
func callerProfile(ctx context.Context) (string, error) {
	c := securityClaims(ctx)
	if c == nil {
		return "", fmt.Errorf("%w: missing claims", models.ErrForbidden)
	}
	pid := c.GetProfileID()
	if pid == "" {
		pid = c.Subject
	}
	if pid == "" {
		return "", fmt.Errorf("%w: profile_id required", models.ErrForbidden)
	}
	return pid, nil
}

// ListApplications returns one page of a job's pipeline.
func (s *Service) ListApplications(ctx context.Context, jobID, stage string, pageSize int32, pageToken string) ([]*models.Application, string, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, "", err
	}
	page, size, err := pageOf(pageSize, pageToken)
	if err != nil {
		return nil, "", err
	}
	rows, err := s.Applications.ListByJob(ctx, sc.TenantID, sc.PartitionID, jobID, stage, page)
	if err != nil {
		return nil, "", err
	}
	keep, next := pagetoken.Next(ids(rows), size)
	return rows[:keep], next, nil
}

func (s *Service) GetApplication(ctx context.Context, id string) (*models.Application, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.Applications.GetInPartition(ctx, sc.TenantID, sc.PartitionID, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, models.ErrNotFound
	}
	return a, nil
}

// ApplicantPortfolio returns the "My work" of an application's candidate.
// The application must be in the caller's workspace (another employer gets
// ErrNotFound), and only an actual application shares it (ErrPrecondition
// otherwise):
//   - the candidate applied themselves (source apply_form, with consent):
//     a profile a recruiter typed in or added from the discoverable talent
//     pool does not share photos (owner decision, 2026-12-03); if that
//     candidate later applies, the application becomes apply_form and
//     shares from then on;
//   - the application is active or hired: a withdrawn application stops
//     sharing, and a rejected applicant's work is no longer needed.
func (s *Service) ApplicantPortfolio(ctx context.Context, applicationID string) (*models.Portfolio, error) {
	a, err := s.GetApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if a.Source != models.SourceApplyForm || a.ConsentAt == nil {
		return nil, fmt.Errorf("%w: the candidate has not applied to this job", models.ErrPrecondition)
	}
	if a.Status != models.AppStatusActive && a.Status != models.AppStatusHired {
		return nil, fmt.Errorf("%w: the application is %s", models.ErrPrecondition, a.Status)
	}
	p, err := s.Portfolios.Portfolio(ctx, a.ProfileID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		p = &models.Portfolio{}
	}
	return p, nil
}

// Advance moves an application to toStage. The stage change, its history
// row, (for hired) the hire outcome and the seeker-visible stage outbox row
// (for a candidate who applied or consented to discovery) are written in one
// transaction that fails with ErrConflict if the application changed since it
// was read, so two concurrent advances cannot both apply.
func (s *Service) Advance(ctx context.Context, applicationID, toStage, note string) (*models.Application, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.GetApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if a.Status != models.AppStatusActive {
		return nil, fmt.Errorf("%w: application not active", models.ErrInvalid)
	}
	if err := models.ValidateAdvance(a.Stage, toStage); err != nil {
		return nil, fmt.Errorf("%w: %w", models.ErrInvalid, err)
	}
	from := a.Stage
	a.Stage = toStage
	fields := []string{"stage"}
	switch toStage {
	case models.StageRejected:
		a.Status = models.AppStatusRejected
		fields = append(fields, "status")
	case models.StageWithdrawn:
		a.Status = models.AppStatusWithdrawn
		fields = append(fields, "status")
	case models.StageHired:
		a.Status = models.AppStatusHired
		fields = append(fields, "status")
	}
	var hire *models.HireOutcome
	if toStage == models.StageHired {
		hire = &models.HireOutcome{
			ApplicationID: a.ID, JobID: a.JobID, ProfileID: a.ProfileID,
			IdempotencyKey: "hire:" + a.ID,
		}
		ref, err := s.Billing.EmitHire(ctx, hire)
		if err != nil {
			return nil, fmt.Errorf("ats: billing: %w", err)
		}
		hire.BillingRef = ref
	}
	ev := &models.StageEvent{FromStage: from, ToStage: toStage, ActorProfileID: sc.ProfileID, Note: note}
	if err := s.Applications.Transition(ctx, a, fields, ev, hire); err != nil {
		return nil, err
	}
	if a.Status != models.AppStatusActive {
		// Rejected, withdrawn or hired: the candidate can no longer book
		// the interviews still proposed (BookMyInterview also refuses).
		s.cancelProposedInterviews(ctx, sc, a.ID, "")
	}
	switch toStage {
	case models.StageRejected:
		s.notifyApplication(ctx, a, s.jobOf(ctx, sc, a.JobID), ApplicationRejected)
	case models.StageHired:
		s.notifyApplication(ctx, a, s.jobOf(ctx, sc, a.JobID), ApplicationHired)
	}
	return a, nil
}

// cancelProposedInterviews cancels the proposed interviews of an
// application or a job; a failure is logged (booking is refused anyway
// once the application or job is no longer open).
func (s *Service) cancelProposedInterviews(ctx context.Context, sc Scope, applicationID, jobID string) {
	if _, err := s.Interviews.CancelProposed(ctx, sc.TenantID, sc.PartitionID, applicationID, jobID); err != nil {
		util.Log(ctx).WithError(err).WithField("application_id", applicationID).WithField("job_id", jobID).
			Error("ats: proposed interviews not canceled")
	}
}

// Hire marks an application hired (from interview it passes offer first).
// Hiring a hired application returns it with its outcome.
func (s *Service) Hire(ctx context.Context, applicationID string) (*models.Application, *models.HireOutcome, error) {
	a, err := s.GetApplication(ctx, applicationID)
	if err != nil {
		return nil, nil, err
	}
	if a.Status == models.AppStatusHired {
		h, err := s.Hires.GetByApplication(ctx, a.ID)
		return a, h, err
	}
	if a.Status != models.AppStatusActive {
		return nil, nil, fmt.Errorf("%w: application not active", models.ErrInvalid)
	}
	switch a.Stage {
	case models.StageInterview:
		if _, err := s.Advance(ctx, applicationID, models.StageOffer, "auto before hire"); err != nil {
			return nil, nil, err
		}
	case models.StageOffer:
	default:
		return nil, nil, fmt.Errorf("%w: must be at interview or offer to hire", models.ErrInvalid)
	}
	a, err = s.Advance(ctx, applicationID, models.StageHired, "hired")
	if err != nil {
		return nil, nil, err
	}
	h, err := s.Hires.GetByApplication(ctx, a.ID)
	return a, h, err
}

// jobOf returns the partition's job, or nil (logged) when it cannot be read.
func (s *Service) jobOf(ctx context.Context, sc Scope, jobID string) *models.Job {
	j, err := s.Jobs.GetInPartition(ctx, sc.TenantID, sc.PartitionID, jobID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("job_id", jobID).Warn("ats: read job")
		return nil
	}
	return j
}

// MyApplications is the signed-in candidate's applications across every
// employer, newest first, one page at a time.
func (s *Service) MyApplications(ctx context.Context, pageSize int32, pageToken string) ([]models.ApplicationDTO, string, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return nil, "", err
	}
	page, size, err := pageOf(pageSize, pageToken)
	if err != nil {
		return nil, "", err
	}
	// Only applications the candidate made or consented to: a profile a
	// recruiter typed into a pipeline is not shown to its owner.
	rows, err := s.Applications.ListByProfileAllTenants(ctx, profileID, page)
	if err != nil {
		return nil, "", err
	}
	keep, next := pagetoken.Next(ids(rows), size)
	rows = rows[:keep]
	jobIDs := make([]string, 0, len(rows))
	for _, a := range rows {
		jobIDs = append(jobIDs, a.JobID)
	}
	jobs, err := s.Jobs.GetAnyPartition(ctx, jobIDs)
	if err != nil {
		return nil, "", err
	}
	out := make([]models.ApplicationDTO, 0, len(rows))
	for _, a := range rows {
		d := models.ApplicationToDTO(a)
		if j := jobs[a.JobID]; j != nil {
			d.JobTitle = j.Title
			d.EmployerName = j.EmployerName
		}
		// The candidate sees their application, not the employer's notes.
		d.Summary, d.Score, d.SourceRef = "", 0, ""
		out = append(out, d)
	}
	return out, next, nil
}

// DeleteMyApplications withdraws and anonymises every application of the
// signed-in candidate at every employer, as part of deleting their Stawi CV
// account (opportunities-matching calls it with the candidate's own token).
// Employers keep the row, marked "Applicant deleted their account", with
// nothing about the person left on it. Safe to call again.
func (s *Service) DeleteMyApplications(ctx context.Context) (repository.CandidateErasure, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return repository.CandidateErasure{}, err
	}
	// An employer's concurrent change to one of the applications rolls the
	// erase back (ErrConflict); it is simply run again on the new state.
	var res repository.CandidateErasure
	for attempt := 1; ; attempt++ {
		res, err = s.Applications.EraseCandidate(ctx, profileID, time.Now().UTC())
		if err == nil {
			break
		}
		if !errors.Is(err, models.ErrConflict) || attempt == 3 {
			return repository.CandidateErasure{}, err
		}
	}
	util.Log(ctx).WithField("applications", res.Applications).WithField("interviews_canceled", res.InterviewsCanceled).
		Info("ats: candidate deleted their account; applications anonymised")
	return res, nil
}

// Application update kinds (the template's status variable).
const (
	ApplicationReceived = "received"
	ApplicationRejected = "rejected"
	ApplicationHired    = "hired"
)

// notifyApplication records the candidate's application-status email; a
// failure is logged, never returned: the pipeline change already happened.
//
// Only a candidate who applied or consented to discovery is emailed; a
// profile a recruiter typed in by hand is not.
func (s *Service) notifyApplication(ctx context.Context, a *models.Application, j *models.Job, status string) {
	if a.ConsentAt == nil {
		return
	}
	if err := s.Notify.EnqueueApplicationUpdate(ctx, a, j, status); err != nil {
		util.Log(ctx).WithError(err).WithField("application_id", a.ID).WithField("status", status).
			Error("ats: application update email not recorded")
	}
}
