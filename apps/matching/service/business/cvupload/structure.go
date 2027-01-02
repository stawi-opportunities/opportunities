package cvupload

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/cv"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// Job lifecycle timings.
const (
	// HeartbeatEvery is how often a running job refreshes its heartbeat.
	HeartbeatEvery = time.Minute
	// HeartbeatStaleAfter is when a running job's consumer counts as dead:
	// the reaper fails it and a redelivery may claim it again.
	HeartbeatStaleAfter = 10 * time.Minute
	// QueuedBackstop fails a job never claimed, long after any GPU backlog
	// or queue retry would have reached it. Queued jobs are otherwise left
	// to the queue.
	QueuedBackstop = 24 * time.Hour
	// A full pool is retried with back-off from heartbeatSubmitBackoff up
	// to heartbeatSubmitBackoffMax, for at most heartbeatSubmitMaxWait:
	// well under HeartbeatStaleAfter, so the claim stays fresh meanwhile.
	heartbeatSubmitBackoff    = 5 * time.Millisecond
	heartbeatSubmitBackoffMax = 250 * time.Millisecond
	heartbeatSubmitMaxWait    = HeartbeatStaleAfter / 4
	// heartbeatStopWait bounds waiting for the heartbeat job to end.
	heartbeatStopWait = 5 * time.Second
	// JobRetention is how long finished jobs are kept.
	JobRetention = 30 * 24 * time.Hour
)

var (
	// ErrStructureRejected reports a job that will not be sectioned: the
	// model could not section the CV, the candidate row is gone, a newer
	// upload superseded it, or it already failed. The job is failed and
	// the message must be acknowledged; redelivery would only repeat work.
	ErrStructureRejected = errors.New("cv structure: job rejected")
	// ErrStructureInProgress reports a job another consumer is running
	// (fresh heartbeat). Retry later.
	ErrStructureInProgress = errors.New("cv structure: job is being processed")
)

// StructureInput is one queued sectioning job.
type StructureInput struct {
	JobID       string
	CandidateID string
	Text        string
}

// StructureResult is a finished sectioning.
type StructureResult struct {
	Fields *extraction.CVFields
	// AlreadyDone is set when the job had finished on an earlier delivery;
	// Fields then come from the stored profile and no model call was made.
	AlreadyDone bool
	// Published is set when that earlier delivery also published the
	// downstream stages (MarkPublished).
	Published bool
}

// MarkPublished records that the downstream stages of a sectioned job
// were published, so a redelivery does not repeat them.
func (s *Service) MarkPublished(ctx context.Context, jobID string) error {
	return s.Jobs.MarkPublished(ctx, jobID)
}

// StructureCV sections in.Text and merges it into the candidate's
// profile, then finishes the job. An inference outage or a storage error
// returns an error the queue retries; anything that cannot succeed by
// retrying returns ErrStructureRejected.
func (s *Service) StructureCV(ctx context.Context, in StructureInput) (*StructureResult, error) {
	if s.Structure == nil || s.Jobs == nil || s.DB == nil {
		return nil, errors.New("cv structure: extractor, job store or database not configured")
	}
	log := util.Log(ctx).WithField("candidate_id", in.CandidateID).WithField("job_id", in.JobID)

	job, claimed, err := s.Jobs.Claim(ctx, in.JobID, s.now().Add(-HeartbeatStaleAfter))
	if err != nil {
		return nil, fmt.Errorf("cv structure: claim: %w", err)
	}
	if !claimed {
		switch job.Status {
		case candidatestore.CVStructureDone:
			// A redelivery (say a downstream publish failed after the
			// merge) must not repeat the GPU work.
			fields, fErr := s.storedFields(ctx, in.CandidateID)
			if fErr != nil {
				return nil, fErr
			}
			return &StructureResult{Fields: fields, AlreadyDone: true, Published: job.PublishedAt != nil}, nil
		case candidatestore.CVStructureFailed:
			return nil, fmt.Errorf("%w: already failed (%s)", ErrStructureRejected, job.ErrorCode)
		default:
			return nil, ErrStructureInProgress
		}
	}

	stop, err := s.heartbeat(ctx, in.JobID)
	if err != nil {
		// Running unheartbeated would let the reaper fail a live job.
		return nil, s.release(ctx, in.JobID, err)
	}
	defer stop()

	if !s.isLatestJob(ctx, in) {
		return nil, s.reject(ctx, in.JobID, "superseded", nil)
	}

	// A person is waiting on this answer: run ahead of background work.
	extracted, err := s.Structure.ExtractCV(extraction.WithChatPriority(ctx, extraction.PriorityInteractive), in.Text)
	if err != nil && extraction.IsUnavailable(err) {
		return nil, s.release(ctx, in.JobID, fmt.Errorf("cv structure: extract: %w", err))
	}
	if err != nil || extracted == nil {
		return nil, s.reject(ctx, in.JobID, "structure_failed", err)
	}

	contact := cv.ParseContactFromText(in.Text)
	existing, _, err := candidatestore.GetProfileFields(ctx, s.DB, in.CandidateID)
	if errors.Is(err, candidatestore.ErrProfileNotFound) {
		return nil, s.reject(ctx, in.JobID, "profile_missing", err)
	}
	if err != nil {
		return nil, s.release(ctx, in.JobID, fmt.Errorf("cv structure: read profile fields: %w", err))
	}
	// A newer upload may have arrived while the model ran: only the
	// latest upload writes the profile.
	if !s.isLatestJob(ctx, in) {
		return nil, s.reject(ctx, in.JobID, "superseded", nil)
	}
	hub, filled := cv.MergeExtractedIntoProfileWithText(existing, extracted, contact, in.Text)
	if hub == nil {
		return nil, s.reject(ctx, in.JobID, "structure_failed", errors.New("profile merge produced no fields"))
	}
	hub.CandidateID = in.CandidateID
	err = candidatestore.PutProfileFields(ctx, s.DB, in.CandidateID, hub)
	if errors.Is(err, candidatestore.ErrProfileNotFound) {
		return nil, s.reject(ctx, in.JobID, "profile_missing", err)
	}
	if err != nil {
		return nil, s.release(ctx, in.JobID, fmt.Errorf("cv structure: write profile fields: %w", err))
	}

	s.syncCVContacts(ctx, in.CandidateID, extracted, contact)
	// Titles and level from the CV sharpen the placement summary; the
	// draft only gains fields it lacks (the candidate may be chatting).
	s.rebuildPlacement(ctx, in.CandidateID, in.Text, hub)
	s.mergeDraft(ctx, in.CandidateID, DraftMerge{}, hub)

	if _, err := s.Jobs.Finish(ctx, in.JobID, candidatestore.CVStructureDone, filled, ""); err != nil {
		// The merge is idempotent; redelivery records the outcome.
		return nil, fmt.Errorf("cv structure: record done: %w", err)
	}
	log.WithField("filled", filled).Info("cv structure: sectioning merged into profile")
	return &StructureResult{Fields: extracted}, nil
}

// reject fails the job and returns ErrStructureRejected. If the failure
// cannot be recorded the error is returned instead, so the message is
// redelivered and the outcome recorded then.
func (s *Service) reject(ctx context.Context, jobID, code string, cause error) error {
	if _, err := s.Jobs.Finish(ctx, jobID, candidatestore.CVStructureFailed, nil, code); err != nil {
		return fmt.Errorf("cv structure: record %s: %w", code, err)
	}
	return errors.Join(fmt.Errorf("%w: %s", ErrStructureRejected, code), cause)
}

// release hands the job back to the queue after a retryable failure and
// returns err, so the redelivery can claim it at once.
func (s *Service) release(ctx context.Context, jobID string, err error) error {
	if rErr := s.Jobs.Release(ctx, jobID); rErr != nil {
		util.Log(ctx).WithError(rErr).WithField("job_id", jobID).
			Warn("cv structure: job not released; a redelivery claims it once its heartbeat is stale")
	}
	return err
}

// ErrHeartbeatUnavailable reports that the worker pool would not take the
// job's heartbeat; the job is released and the message retried.
var ErrHeartbeatUnavailable = errors.New("cv structure: heartbeat could not start")

// heartbeat refreshes the job's heartbeat until the returned stop is
// called. It runs as a Frame worker-pool job for the life of this call;
// a full pool is retried with backoff, then reported as
// ErrHeartbeatUnavailable. Without a pool (Workers nil) there is no
// heartbeat and a running job counts as stale after HeartbeatStaleAfter.
func (s *Service) heartbeat(ctx context.Context, jobID string) (stop func(), err error) {
	if s.Workers == nil {
		return func() {}, nil
	}
	hbCtx, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	job := workerpool.NewJob(func(jobCtx context.Context, _ workerpool.JobResultPipe[struct{}]) error {
		defer close(finished)
		t := time.NewTicker(HeartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-jobCtx.Done():
				return nil
			case <-t.C:
				if err := s.Jobs.Heartbeat(jobCtx, jobID); err != nil && jobCtx.Err() == nil {
					util.Log(jobCtx).WithError(err).WithField("job_id", jobID).Warn("cv structure: heartbeat failed")
				}
			}
		}
	})
	if err := s.submitWithBackPressure(hbCtx, job); err != nil {
		cancel()
		return nil, errors.Join(ErrHeartbeatUnavailable, err)
	}
	return func() {
		cancel()
		// A job still queued in a saturated or stopping pool returns as
		// soon as it starts; do not wait on a pool that may never run it.
		select {
		case <-finished:
		case <-time.After(heartbeatStopWait):
		}
	}, nil
}

// submitWithBackPressure submits job, waiting with back-off while the pool
// stays full and ctx is alive, as Frame's queue subscriber does: handing
// the message back at once would spend a delivery attempt per busy moment
// and reach MaxDeliver under sustained load without any work done. It
// gives up after HeartbeatSubmitWait (default heartbeatSubmitMaxWait; the
// claim must not go stale) or
// on any error other than a full pool.
func (s *Service) submitWithBackPressure(ctx context.Context, job workerpool.Job[struct{}]) error {
	err := workerpool.SubmitJob(ctx, s.Workers, job)
	if !workerpool.IsPoolOverload(err) {
		return err
	}
	maxWait := s.HeartbeatSubmitWait
	if maxWait <= 0 {
		maxWait = heartbeatSubmitMaxWait
	}
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	delay := heartbeatSubmitBackoff
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return err
		case <-timer.C:
		}
		err = workerpool.SubmitJob(ctx, s.Workers, job)
		if !workerpool.IsPoolOverload(err) {
			return err
		}
		delay = min(delay*2, heartbeatSubmitBackoffMax)
		timer.Reset(delay)
	}
}

// isLatestJob reports whether in is the candidate's newest upload.
func (s *Service) isLatestJob(ctx context.Context, in StructureInput) bool {
	// Only a newer job known to be queued supersedes: a reserved one may
	// still fail to enqueue, and the older upload must not be lost to it.
	latest, err := s.Jobs.LatestQueued(ctx, in.CandidateID)
	return err != nil || latest.ID == in.JobID
}

// storedFields rebuilds the sectioned fields from the merged profile hub,
// for downstream stages on a redelivery.
func (s *Service) storedFields(ctx context.Context, candidateID string) (*extraction.CVFields, error) {
	pf, _, err := candidatestore.GetProfileFields(ctx, s.DB, candidateID)
	if err != nil {
		return nil, fmt.Errorf("cv structure: read merged profile: %w", err)
	}
	return FieldsFromProfile(pf), nil
}

// FieldsFromProfile maps a merged profile hub back onto CVFields.
// Contact details are not stored on the hub and stay empty.
func FieldsFromProfile(pf *candidatestore.ProfileFields) *extraction.CVFields {
	if pf == nil {
		return &extraction.CVFields{}
	}
	f := &extraction.CVFields{
		Name:               pf.Name,
		CurrentTitle:       pf.CurrentTitle,
		Bio:                pf.Bio,
		Seniority:          pf.Seniority,
		YearsExperience:    pf.YearsExperience,
		StrongSkills:       pf.StrongSkills,
		WorkingSkills:      pf.WorkingSkills,
		ToolsFrameworks:    pf.ToolsFrameworks,
		Certifications:     pf.Certifications,
		PreferredRoles:     pf.PreferredRoles,
		Languages:          pf.Languages,
		Education:          pf.Education,
		PreferredLocations: pf.Locations,
		RemotePreference:   pf.RemotePref,
		Currency:           pf.Currency,
	}
	if len(pf.Industries) > 0 {
		f.PrimaryIndustry = pf.Industries[0]
	}
	if pf.SalaryMin > 0 {
		f.SalaryMin = fmt.Sprintf("%.0f", pf.SalaryMin)
	}
	if pf.SalaryMax > 0 {
		f.SalaryMax = fmt.Sprintf("%.0f", pf.SalaryMax)
	}
	for _, w := range pf.WorkHistory {
		f.WorkHistory = append(f.WorkHistory, extraction.WorkHistoryEntry{
			Company: str(w["company"]), Title: str(w["title"]),
			StartDate: str(w["start_date"]), EndDate: str(w["end_date"]), Summary: str(w["summary"]),
		})
	}
	for _, e := range pf.EducationHistory {
		f.EducationHistory = append(f.EducationHistory, extraction.EducationEntry{
			School: str(e["school"]), Degree: str(e["degree"]), Field: str(e["field"]),
			StartDate: str(e["start_date"]), EndDate: str(e["end_date"]), Notes: str(e["notes"]),
		})
	}
	return f
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// ReaperBatchLimit bounds how many stale jobs and rows the reaper handles
// per Trustage pass.
const ReaperBatchLimit = 500

// ReaperSummary is one reaper pass's outcome.
type ReaperSummary struct {
	Failed int64
	Purged int64
}

// ReaperRunner adapts ReapOnce to the Trustage-scheduled reaper endpoint.
type ReaperRunner struct {
	Jobs  candidatestore.CVJobRepository
	Now   func() time.Time
	Limit int
}

// RunOnce runs one bounded reaper pass at the runner's clock.
func (r ReaperRunner) RunOnce(ctx context.Context) (ReaperSummary, error) {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	return ReapOnceLimit(ctx, r.Jobs, now(), r.Limit)
}

// ReapOnce runs one bounded reaper pass at now with ReaperBatchLimit.
func ReapOnce(ctx context.Context, jobs candidatestore.CVJobRepository, now time.Time) (ReaperSummary, error) {
	return ReapOnceLimit(ctx, jobs, now, ReaperBatchLimit)
}

// ReapOnceLimit fails bounded batches of jobs whose consumer died (heartbeat
// older than HeartbeatStaleAfter) or that were never claimed within
// QueuedBackstop, and deletes finished jobs and old upload attempts past
// JobRetention. Queued jobs younger than the backstop are left to the queue,
// however long the GPU backlog. It is the Trustage-scheduled replacement for
// the old in-process loop; a failed step returns an error so Trustage retries.
func ReapOnceLimit(ctx context.Context, jobs candidatestore.CVJobRepository, now time.Time, limit int) (ReaperSummary, error) {
	var sum ReaperSummary
	if jobs == nil {
		return sum, nil
	}
	if limit <= 0 {
		limit = ReaperBatchLimit
	}
	log := util.Log(ctx)
	n, reapErr := jobs.Reap(ctx, now.Add(-HeartbeatStaleAfter), now.Add(-QueuedBackstop), limit)
	sum.Failed = n
	switch {
	case reapErr != nil && ctx.Err() == nil:
		log.WithError(reapErr).Warn("cv structure: stale job sweep failed")
	case reapErr == nil && n > 0:
		log.WithField("failed", n).Warn("cv structure: failed stale sectioning jobs")
	}
	purged, purgeErr := jobs.Purge(ctx, now.Add(-JobRetention), limit)
	sum.Purged = purged
	if purgeErr != nil && ctx.Err() == nil {
		log.WithError(purgeErr).Warn("cv structure: job retention sweep failed")
	}
	return sum, errors.Join(reapErr, purgeErr)
}
