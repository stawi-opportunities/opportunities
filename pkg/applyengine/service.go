package applyengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/xid"
)

// UpdatePreferencesInput is the candidate's explicit opt-in/withdrawal.
type UpdatePreferencesInput struct {
	Enabled        bool   `json:"enabled"`
	ConsentVersion string `json:"consent_version"`
	Accept         bool   `json:"accept"`
}

// PlanInput is one plan/preview request.
type PlanInput struct {
	CandidateID string
	Opportunity Opportunity
	Candidate   CandidateInfo
}

// SubmitInput is one explicit submission confirmation. Confirmed and Consent
// must both be true; the service refuses otherwise.
type SubmitInput struct {
	CandidateID    string
	Opportunity    Opportunity
	Candidate      CandidateInfo
	IdempotencyKey string
	CoverNote      string
	Consent        bool
	Confirmed      bool
}

// TimelineFunc records a timeline/outcome event when an attempt links to a
// real application. It is optional and best-effort from the service's view.
type TimelineFunc func(ctx context.Context, candidateID, applicationID string, status AttemptStatus, data map[string]any)

// Service coordinates adapter detection, consent, idempotent attempts and
// status history.
type Service struct {
	Registry *Registry
	Store    *Store
	Now      func() time.Time
	NewID    func() string
	Timeline TimelineFunc
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) newID() string {
	if s != nil && s.NewID != nil {
		return s.NewID()
	}
	return xid.New().String()
}

// GetPreferences returns the candidate's opt-in/consent state.
func (s *Service) GetPreferences(ctx context.Context, candidateID string) (Preferences, error) {
	if s == nil || s.Store == nil {
		return Preferences{}, ErrNotConfigured
	}
	return s.Store.GetPreferences(ctx, candidateID)
}

// UpdatePreferences enables or withdraws candidate consent. Enabling requires
// the current consent statement version and explicit accept=true.
func (s *Service) UpdatePreferences(ctx context.Context, candidateID string, in UpdatePreferencesInput) (Preferences, error) {
	if s == nil || s.Store == nil {
		return Preferences{}, ErrNotConfigured
	}
	now := s.now()
	p := Preferences{CandidateID: candidateID, Enabled: in.Enabled}
	if in.Enabled {
		if !in.Accept || strings.TrimSpace(in.ConsentVersion) != ConsentVersion {
			return Preferences{}, ErrConsentRequired
		}
		p.ConsentVersion = ConsentVersion
		p.ConsentAt = &now
	} else {
		p.ConsentVersion = ""
		p.ConsentAt = nil
	}
	return s.Store.SavePreferences(ctx, p)
}

// Plan resolves a target through the registry and returns the adapter's
// honest plan/preview with required items, missing items, mode and warnings.
func (s *Service) Plan(ctx context.Context, in PlanInput) (Plan, error) {
	if s == nil || s.Registry == nil || s.Store == nil {
		return Plan{}, ErrNotConfigured
	}
	if strings.TrimSpace(in.CandidateID) == "" {
		return Plan{}, fmt.Errorf("%w: candidate_id required", ErrInvalidInput)
	}
	prefs, err := s.Store.GetPreferences(ctx, in.CandidateID)
	if err != nil {
		return Plan{}, err
	}
	adapter, target, err := s.Registry.Resolve(in.Opportunity, s.now())
	if err != nil {
		return Plan{}, err
	}
	plan, err := adapter.Plan(ctx, PlanRequest{
		CandidateID: in.CandidateID, Opportunity: in.Opportunity, Target: target,
		Candidate: in.Candidate, Preferences: prefs, Now: s.now(),
	})
	if err != nil {
		return Plan{}, err
	}
	plan.OptedIn = prefs.Enabled
	plan.ConsentRecorded = prefs.ConsentAt != nil && prefs.ConsentVersion == ConsentVersion
	plan.ConsentVersion = ConsentVersion
	if plan.Mode == ModeAutoSubmit && !plan.OptedIn {
		plan.Warnings = append(plan.Warnings, "Enable auto-apply consent and confirm before Stawi CV can submit this application.")
	}
	return plan, nil
}

// Submit performs one explicitly confirmed, idempotent submission attempt.
// The same idempotency key replays the stored attempt; a second explicit
// attempt for an already-applied Stawi CV job returns the existing application
// and never creates a duplicate.
func (s *Service) Submit(ctx context.Context, in SubmitInput) (Submission, error) {
	if s == nil || s.Registry == nil || s.Store == nil {
		return Submission{}, ErrNotConfigured
	}
	key := strings.TrimSpace(in.IdempotencyKey)
	if key == "" || len(key) > 200 {
		return Submission{}, ErrIdempotencyKey
	}
	if strings.TrimSpace(in.CandidateID) == "" {
		return Submission{}, fmt.Errorf("%w: candidate_id required", ErrInvalidInput)
	}
	if existing, err := s.Store.FindAttemptByKey(ctx, in.CandidateID, key); err == nil {
		existing.Replayed = true
		return *existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Submission{}, err
	}
	if !in.Confirmed {
		return Submission{}, ErrConfirmRequired
	}
	if !in.Consent {
		return Submission{}, ErrConsentRequired
	}
	prefs, err := s.Store.GetPreferences(ctx, in.CandidateID)
	if err != nil {
		return Submission{}, err
	}
	if !prefs.Enabled || prefs.ConsentAt == nil || prefs.ConsentVersion != ConsentVersion {
		return Submission{}, ErrNotOptedIn
	}

	adapter, target, err := s.Registry.Resolve(in.Opportunity, s.now())
	if err != nil {
		return Submission{}, err
	}
	if target.Closed {
		if target.ClosedReason == "job_closed" {
			return Submission{}, ErrJobClosed
		}
		return Submission{}, fmt.Errorf("%w: %s", ErrJobClosed, target.ClosedReason)
	}
	plan, err := adapter.Plan(ctx, PlanRequest{
		CandidateID: in.CandidateID, Opportunity: in.Opportunity, Target: target,
		Candidate: in.Candidate, Preferences: prefs, Now: s.now(),
	})
	if err != nil {
		return Submission{}, err
	}
	if !plan.Eligible || plan.Mode == ModeUnsupported {
		if plan.BlockedReason == "job_closed" {
			return Submission{}, ErrJobClosed
		}
		return Submission{}, ErrUnsupported
	}

	reqSnapshot, _ := json.Marshal(map[string]any{
		"mode": plan.Mode, "target_kind": target.Kind, "adapter_key": target.AdapterKey,
		"cover_note": strings.TrimSpace(in.CoverNote), "consent_version": prefs.ConsentVersion,
	})
	source := "external"
	if target.Kind == TargetStawiCV {
		source = "stawi_hire"
	}
	attemptID := s.newID()
	sub, created, err := s.Store.CreateAttempt(ctx, SubmissionAttemptRecord{
		AttemptID: attemptID, CandidateID: in.CandidateID, IdempotencyKey: key,
		OpportunityID: in.Opportunity.ID, JobTitle: in.Opportunity.Title,
		Employer: in.Opportunity.Employer, JobURL: in.Opportunity.ApplyURL,
		JobSource: in.Opportunity.JobSource, AdapterKey: target.AdapterKey,
		Mode: string(plan.Mode), Status: string(StatusPending), Source: source,
		ConsentVersion: prefs.ConsentVersion, ConsentAt: prefs.ConsentAt,
		Request: reqSnapshot, Result: json.RawMessage(`{}`),
	})
	if err != nil {
		return Submission{}, err
	}
	if !created {
		sub.Replayed = true
		return *sub, nil
	}
	_ = s.Store.AddEvent(ctx, in.CandidateID, attemptID, string(StatusPending), "attempt created after explicit confirmation")

	result, submitErr := adapter.Submit(ctx, SubmitRequest{
		AttemptID: attemptID, IdempotencyKey: key, CandidateID: in.CandidateID,
		Opportunity: in.Opportunity, Target: target, Candidate: in.Candidate,
		Preferences: prefs, CoverNote: in.CoverNote, Consent: in.Consent,
		Confirmed: in.Confirmed, Now: s.now(),
	})
	if submitErr != nil {
		_ = s.Store.UpdateAttempt(ctx, attemptID, string(StatusFailed), "", "", submitErr.Error(), map[string]any{"error": submitErr.Error()})
		_ = s.Store.AddEvent(ctx, in.CandidateID, attemptID, string(StatusFailed), submitErr.Error())
		failed, gErr := s.Store.GetAttempt(ctx, in.CandidateID, attemptID)
		if gErr == nil {
			return *failed, submitErr
		}
		return Submission{}, submitErr
	}

	status := result.Status
	if status == "" {
		switch plan.Mode {
		case ModeAutoSubmit:
			status = StatusSubmitted
		case ModeAssistedPrepare:
			status = StatusPrepared
		default:
			status = StatusExternalDeeplink
		}
	}
	resultMap := adapterResultMap(result)
	if err := s.Store.UpdateAttempt(ctx, attemptID, string(status), result.ApplicationID, source, "", resultMap); err != nil {
		return Submission{}, err
	}
	detail := result.Message
	if detail == "" {
		detail = "status " + string(status)
	}
	_ = s.Store.AddEvent(ctx, in.CandidateID, attemptID, string(status), detail)
	if s.Timeline != nil && result.ApplicationID != "" {
		s.Timeline(ctx, in.CandidateID, result.ApplicationID, status, map[string]any{
			"attempt_id": attemptID, "adapter_key": target.AdapterKey, "mode": plan.Mode,
			"created": result.Created, "submitted": result.Submitted,
		})
	}
	saved, err := s.Store.GetAttempt(ctx, in.CandidateID, attemptID)
	if err != nil {
		return Submission{}, err
	}
	return *saved, nil
}

func adapterResultMap(r AdapterResult) map[string]any {
	pack := r.Pack
	var packMap any
	if pack != nil {
		packMap = pack
	}
	warnings := r.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	detail := r.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	return map[string]any{
		"status": r.Status, "submitted": r.Submitted, "created": r.Created,
		"application_id": r.ApplicationID, "apply_url": r.ApplyURL, "mode": r.Mode,
		"message": r.Message, "warnings": warnings, "pack": packMap, "detail": detail,
	}
}

// GetAttempt returns a candidate-owned attempt with history and an adapter
// status check when the adapter is available.
func (s *Service) GetAttempt(ctx context.Context, candidateID, attemptID string) (Submission, error) {
	if s == nil || s.Store == nil {
		return Submission{}, ErrNotConfigured
	}
	sub, err := s.Store.GetAttempt(ctx, candidateID, attemptID)
	if err != nil {
		return Submission{}, err
	}
	if s.Registry != nil {
		if adapter := s.Registry.Adapter(sub.AdapterKey); adapter != nil {
			if st, stErr := adapter.Status(ctx, StatusRequest{
				CandidateID: candidateID, AttemptID: attemptID, ApplicationID: sub.ApplicationID,
				Target: Target{OpportunityID: sub.OpportunityID, ApplyURL: sub.JobURL, AdapterKey: sub.AdapterKey},
			}); stErr == nil {
				sub.AdapterStatus = &st
			}
		}
	}
	return *sub, nil
}

// ListAttempts returns the candidate's submission history newest first.
func (s *Service) ListAttempts(ctx context.Context, candidateID string) ([]Submission, error) {
	if s == nil || s.Store == nil {
		return nil, ErrNotConfigured
	}
	return s.Store.ListAttempts(ctx, candidateID, 50)
}
