package applications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ApplicationDeadline resolves the real deadline for a tracked application.
// Candidate-entered metadata wins, then the stored job posting deadline. It
// never estimates or invents a deadline.
func ApplicationDeadline(app *Application, job *JobContext) *time.Time {
	if app != nil && app.Metadata != nil {
		if raw, ok := app.Metadata["deadline"].(string); ok {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil {
				u := t.UTC()
				return &u
			}
		}
	}
	if job != nil && job.Deadline != nil && !job.Deadline.IsZero() {
		t := job.Deadline.UTC()
		return &t
	}
	return nil
}

// ResponseEvidenceReason reports why a "did you hear back?" prompt must not
// fire for this application. An empty reason means no response evidence is
// recorded. It checks only structured evidence and never reads mailbox
// bodies, tokens or sender addresses.
func (s *Store) ResponseEvidenceReason(ctx context.Context, app *Application) (string, error) {
	if s == nil || s.db == nil || app == nil {
		return "", errors.New("applications: database not configured")
	}
	if app.Status.IsTerminal() || IsTerminalSeekerStage(CanonicalTrackerStage(app.SeekerStage, app.Status)) {
		return "application_terminal", nil
	}
	if app.Metadata != nil {
		if v, ok := app.Metadata["job_closed_at"].(string); ok && strings.TrimSpace(v) != "" {
			return "job_closed", nil
		}
	}
	if app.LastEmployerEventAt != nil {
		return "employer_event", nil
	}
	if CanonicalTrackerStage(app.SeekerStage, app.Status) != SeekerApplied {
		return "stage_updated", nil
	}
	var stateOutcome, verification string
	err := s.db.QueryRowContext(ctx, `
SELECT current_outcome, verification
FROM application_outcome_states
WHERE candidate_id = $1 AND application_id = $2`, app.CandidateID, app.ApplicationID).
		Scan(&stateOutcome, &verification)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("applications: response evidence state: %w", err)
	}
	if err == nil {
		if stateOutcome != "" && stateOutcome != string(OutcomeApplied) {
			return "outcome_recorded", nil
		}
		switch NormalizeOutcomeVerification(OutcomeVerification(verification)) {
		case VerificationATSReported, VerificationEmailDetected, VerificationEmailConfirmed, VerificationCorroborated:
			return "outcome_evidence", nil
		}
	}
	var hasOutcomeEvidence bool
	err = s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM application_outcome_events
   WHERE candidate_id = $1 AND application_id = $2
     AND (verification IN ('ats_reported', 'platform_confirmed', 'corroborated',
                           'email_detected', 'email_confirmed')
          OR event_type IN ('employer_milestone', 'job_closed')
          OR outcome NOT IN ('', 'applied'))
)`, app.CandidateID, app.ApplicationID).Scan(&hasOutcomeEvidence)
	if err != nil {
		return "", fmt.Errorf("applications: response evidence events: %w", err)
	}
	if hasOutcomeEvidence {
		return "outcome_evidence", nil
	}
	var hasEmailSignal bool
	err = s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM email_application_signals
   WHERE candidate_id = $1 AND application_id = $2
     AND status IN ('suggested', 'confirmed')
)`, app.CandidateID, app.ApplicationID).Scan(&hasEmailSignal)
	if err != nil {
		if isUndefinedTable(err) {
			return "", nil
		}
		return "", fmt.Errorf("applications: response evidence email signal: %w", err)
	}
	if hasEmailSignal {
		return "email_signal", nil
	}
	return "", nil
}

// MergeMetadata merges a JSON object into an application's metadata for the
// owning candidate. It never touches another candidate's row.
func (s *Store) MergeMetadata(ctx context.Context, candidateID, applicationID string, patch map[string]any) (*Application, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("applications: database not configured")
	}
	if patch == nil {
		patch = map[string]any{}
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return nil, fmt.Errorf("applications: encode metadata patch: %w", err)
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE applications
   SET metadata = COALESCE(metadata, '{}'::jsonb) || $3::jsonb,
       updated_at = now()
 WHERE application_id = $1 AND candidate_id = $2`,
		applicationID, candidateID, string(raw))
	if err != nil {
		return nil, fmt.Errorf("applications: merge metadata: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetByID(ctx, applicationID)
}

// SaveApplyPackMetadata stores the grounded external application pack on the
// candidate's application. It contains only fields already in the candidate's
// profile/CV and job snapshot; no third-party credentials or mailbox data.
func (s *Store) SaveApplyPackMetadata(ctx context.Context, candidateID, applicationID string, pack any, preparedAt time.Time) (*Application, error) {
	return s.MergeMetadata(ctx, candidateID, applicationID, map[string]any{
		"apply_pack":             pack,
		"apply_pack_prepared_at": preparedAt.UTC().Format(time.RFC3339),
	})
}

// UpdateExternalDeadline sets or clears the candidate-entered real deadline
// stored on an external application's metadata.
func (s *Store) UpdateExternalDeadline(ctx context.Context, candidateID, applicationID string, deadline *time.Time) (*Application, error) {
	cur, err := s.GetByID(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if cur.CandidateID != candidateID {
		return nil, ErrNotFound
	}
	if cur.Source != string(SourceExternal) {
		return nil, ErrNotExternal
	}
	if deadline == nil {
		_, err = s.db.ExecContext(ctx, `
UPDATE applications
   SET metadata = COALESCE(metadata, '{}'::jsonb) - 'deadline', updated_at = now()
 WHERE application_id = $1 AND candidate_id = $2`, applicationID, candidateID)
	} else {
		_, err = s.db.ExecContext(ctx, `
UPDATE applications
   SET metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object('deadline', $3::text),
       updated_at = now()
 WHERE application_id = $1 AND candidate_id = $2`, applicationID, candidateID, deadline.UTC().Format(time.RFC3339))
	}
	if err != nil {
		return nil, fmt.Errorf("applications: update external deadline: %w", err)
	}
	return s.GetByID(ctx, applicationID)
}
