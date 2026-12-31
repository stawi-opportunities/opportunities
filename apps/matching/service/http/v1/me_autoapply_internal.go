package v1

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
)

// HireApplyClient is the Stawi Hire/ATS candidate apply contract
// (*account.ATSApplications).
type HireApplyClient interface {
	ApplyToJob(ctx context.Context, profileID, jobID, coverNote string, consent bool) (account.OnSiteApplication, bool, error)
}

// AutoApplyInternalSubmitter implements the Stawi CV/Stawi Hire internal
// submission path: it calls the existing ApplyToJob contract with the
// candidate's own token, links the candidate_application tracker record to
// the employer applicant id, and records timeline/outcome events.
type AutoApplyInternalSubmitter struct {
	ATS      HireApplyClient
	Store    *applications.Store
	Events   *applications.EventLog
	Outcomes *applications.OutcomeStore
	Now      func() time.Time
}

func (s *AutoApplyInternalSubmitter) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *AutoApplyInternalSubmitter) ApplyInternal(ctx context.Context, in applyengine.InternalApplyRequest) (applyengine.InternalApplyResult, error) {
	if s == nil || s.ATS == nil || s.Store == nil {
		return applyengine.InternalApplyResult{}, applyengine.ErrNotConfigured
	}
	atsApp, created, err := s.ATS.ApplyToJob(ctx, in.CandidateID, in.JobID, in.CoverNote, in.Consent)
	if err != nil {
		return applyengine.InternalApplyResult{}, fmt.Errorf("autoapply: apply to Stawi Hire job: %w", err)
	}
	now := s.now()
	appliedAt := now
	if atsApp.AppliedAt != nil && !atsApp.AppliedAt.IsZero() {
		appliedAt = atsApp.AppliedAt.UTC()
	}
	updatedAt := now
	if atsApp.LastChangeAt != nil && !atsApp.LastChangeAt.IsZero() {
		updatedAt = atsApp.LastChangeAt.UTC()
	}
	jobTitle := atsApp.JobTitle
	if jobTitle == "" {
		jobTitle = in.Title
	}
	employer := atsApp.Employer
	if employer == "" {
		employer = in.Employer
	}
	synced, changed, err := s.Store.SyncHireApplication(ctx, in.CandidateID, applications.HireApplicationSync{
		ApplicationID: atsApp.ID, JobID: in.JobID, OpportunityID: in.OpportunityID,
		JobTitle: jobTitle, EmployerName: employer,
		Stage: atsApp.Stage, Status: atsApp.Status,
		CreatedAt: appliedAt, UpdatedAt: updatedAt,
	})
	if err != nil {
		return applyengine.InternalApplyResult{}, fmt.Errorf("autoapply: link candidate application: %w", err)
	}
	if s.Events != nil && synced != nil {
		kind := applications.EventKindSubmissionSucceeded
		eventID := "autoapply:submitted:" + synced.ApplicationID
		if created {
			eventID = "autoapply:created:" + synced.ApplicationID
		}
		_ = s.Events.Write(ctx, applications.Event{
			EventID: eventID, OccurredAt: appliedAt,
			ApplicationID: synced.ApplicationID, CandidateID: synced.CandidateID,
			Kind: kind, FromStatus: synced.Status, ToStatus: synced.Status,
			Actor: applications.ActorUser,
			Data: map[string]any{
				"source": "auto_apply", "adapter": "stawi_cv", "employer_application_id": atsApp.ID,
				"created": created, "updated": changed, "stage": atsApp.Stage, "status": atsApp.Status,
			},
		})
	}
	if s.Outcomes != nil && synced != nil {
		state, stErr := s.Outcomes.GetState(ctx, synced.ApplicationID)
		shouldRecord := errors.Is(stErr, applications.ErrNotFound) ||
			(stErr == nil && (state.CurrentOutcome == "" || state.CurrentOutcome == applications.OutcomeApplied))
		if shouldRecord {
			_, _ = s.Outcomes.Record(ctx, applications.OutcomeEventInput{
				CandidateID: synced.CandidateID, ApplicationID: synced.ApplicationID,
				EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
				Verification: applications.VerificationPlatformConfirmed,
				Source:       applications.SourceStawiHire, Channel: synced.Channel,
				JobSource: synced.JobSource, Actor: applications.ActorUser,
				OccurredAt: appliedAt, AppliedAt: &appliedAt,
				DedupeKey: "applied:" + synced.ApplicationID,
				Data:      map[string]any{"source": "stawi_hire", "via": "auto_apply"},
			})
		}
	}
	return applyengine.InternalApplyResult{
		ApplicationID: synced.ApplicationID, Created: created,
		Status: atsApp.Status, Stage: atsApp.Stage,
	}, nil
}
