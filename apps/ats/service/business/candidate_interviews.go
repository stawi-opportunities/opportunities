package business

import (
	"context"
	"fmt"
	"strings"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// candidateApplication is the caller's own application (one they made or
// consented to) and a context bound to the employer's partition it lives
// in. Anyone else's application, or one that does not exist, is NotFound.
func (s *Service) candidateApplication(ctx context.Context, applicationID string) (context.Context, Scope, *models.Application, error) {
	profileID, err := callerProfile(ctx)
	if err != nil {
		return ctx, Scope{}, nil, err
	}
	applicationID = strings.TrimSpace(applicationID)
	if applicationID == "" {
		return ctx, Scope{}, nil, fmt.Errorf("%w: application_id required", models.ErrInvalid)
	}
	a, err := s.Applications.GetForCandidate(ctx, applicationID, profileID)
	if err != nil {
		return ctx, Scope{}, nil, err
	}
	if a == nil {
		return ctx, Scope{}, nil, fmt.Errorf("%w: application", models.ErrNotFound)
	}
	bound, err := BindPartition(ctx, a.TenantID, a.PartitionID)
	if err != nil {
		return ctx, Scope{}, nil, err
	}
	return bound, Scope{TenantID: a.TenantID, PartitionID: a.PartitionID, ProfileID: profileID}, a, nil
}

// candidateInterview is an interview of the caller's own application.
func (s *Service) candidateInterview(ctx context.Context, applicationID, interviewID string) (context.Context, Scope, *models.Interview, error) {
	bound, sc, a, err := s.candidateApplication(ctx, applicationID)
	if err != nil {
		return ctx, sc, nil, err
	}
	iv, err := s.Interviews.GetInPartition(bound, sc.TenantID, sc.PartitionID, strings.TrimSpace(interviewID))
	if err != nil {
		return ctx, sc, nil, err
	}
	if iv == nil || iv.ApplicationID != a.ID {
		return ctx, sc, nil, fmt.Errorf("%w: interview", models.ErrNotFound)
	}
	// Only an open application to an open job can still be scheduled.
	if a.Status != models.AppStatusActive {
		return ctx, sc, nil, fmt.Errorf("%w: this application is no longer open", models.ErrInvalid)
	}
	j, err := s.Jobs.GetInPartition(bound, sc.TenantID, sc.PartitionID, a.JobID)
	if err != nil {
		return ctx, sc, nil, err
	}
	if j == nil || j.Status == models.JobStatusClosed {
		return ctx, sc, nil, fmt.Errorf("%w: this job is closed", models.ErrInvalid)
	}
	return bound, sc, iv, nil
}

// MyInterviews is the interviews of the caller's own application, newest
// first, without the employer's panel.
func (s *Service) MyInterviews(ctx context.Context, applicationID string) ([]*models.Interview, error) {
	bound, sc, a, err := s.candidateApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	rows, err := s.Interviews.ListByApplication(bound, sc.TenantID, sc.PartitionID, a.ID, 100)
	if err != nil {
		return nil, err
	}
	for _, iv := range rows {
		iv.PanelJSON, iv.CalendarBookingID = "[]", ""
	}
	return rows, nil
}

// MyInterviewSlots is the open times of an interview of the caller's own
// application (the employer's panel availability, from service_calendar in
// the employer's partition).
func (s *Service) MyInterviewSlots(ctx context.Context, applicationID, interviewID string) ([]models.Slot, error) {
	if err := s.requireCalendar(); err != nil {
		return nil, err
	}
	bound, sc, iv, err := s.candidateInterview(ctx, applicationID, interviewID)
	if err != nil {
		return nil, err
	}
	if iv.Status != models.InterviewProposed {
		return nil, nil
	}
	return s.slotsFor(bound, sc, iv, "")
}

// BookMyInterview books one of the open times of an interview of the
// caller's own application.
func (s *Service) BookMyInterview(ctx context.Context, applicationID string, in BookInterviewInput) (*models.Interview, error) {
	if err := s.requireCalendar(); err != nil {
		return nil, err
	}
	bound, sc, iv, err := s.candidateInterview(ctx, applicationID, in.InterviewID)
	if err != nil {
		return nil, err
	}
	out, err := s.book(bound, sc, iv, in.Start, "")
	if err != nil {
		return nil, err
	}
	out.PanelJSON, out.CalendarBookingID = "[]", ""
	return out, nil
}
