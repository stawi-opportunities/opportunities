package applyengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rs/xid"
)

// SubmitPreferenceRecord is the candidate's persistent submission opt-in and
// consent statement version. Both default off.
type SubmitPreferenceRecord struct {
	CandidateID    string `gorm:"primaryKey;type:text"`
	Enabled        bool   `gorm:"not null;default:false"`
	ConsentVersion string `gorm:"type:text;not null;default:''"`
	ConsentAt      *time.Time
	CreatedAt      time.Time `gorm:"not null;default:now()"`
	UpdatedAt      time.Time `gorm:"not null;default:now()"`
}

func (SubmitPreferenceRecord) TableName() string { return "application_submit_preferences" }

// SubmissionAttemptRecord is one durable application submission attempt,
// keyed idempotently by (candidate_id, idempotency_key). It stores no
// third-party passwords or secrets.
type SubmissionAttemptRecord struct {
	AttemptID      string `gorm:"primaryKey;type:text"`
	CandidateID    string `gorm:"type:text;not null;uniqueIndex:application_submission_attempts_idem_idx,priority:1;index:application_submission_attempts_candidate_idx,priority:1"`
	IdempotencyKey string `gorm:"type:text;not null;uniqueIndex:application_submission_attempts_idem_idx,priority:2"`
	OpportunityID  string `gorm:"type:text;not null;default:''"`
	JobTitle       string `gorm:"type:text;not null;default:''"`
	Employer       string `gorm:"type:text;not null;default:''"`
	JobURL         string `gorm:"type:text;not null;default:''"`
	JobSource      string `gorm:"type:text;not null;default:''"`
	AdapterKey     string `gorm:"type:text;not null;default:''"`
	Mode           string `gorm:"type:text;not null;default:''"`
	Status         string `gorm:"type:text;not null;default:'pending';index:application_submission_attempts_candidate_idx,priority:2,sort:desc"`
	ApplicationID  string `gorm:"type:text;not null;default:''"`
	Source         string `gorm:"type:text;not null;default:''"`
	ConsentVersion string `gorm:"type:text;not null;default:''"`
	ConsentAt      *time.Time
	Request        json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	Result         json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	ErrorText      string          `gorm:"type:text;not null;default:''"`
	CreatedAt      time.Time       `gorm:"not null;default:now()"`
	UpdatedAt      time.Time       `gorm:"not null;default:now()"`
}

func (SubmissionAttemptRecord) TableName() string { return "application_submission_attempts" }

// SubmissionEventRecord is the attempt status history (attempt_created,
// validation, adapter result, failure, status check).
type SubmissionEventRecord struct {
	EventID     string    `gorm:"primaryKey;type:text"`
	AttemptID   string    `gorm:"type:text;not null;index:application_submission_events_attempt_idx,priority:1"`
	CandidateID string    `gorm:"type:text;not null;index:application_submission_events_candidate_idx"`
	Status      string    `gorm:"type:text;not null"`
	Detail      string    `gorm:"type:text;not null;default:''"`
	CreatedAt   time.Time `gorm:"not null;default:now();index:application_submission_events_attempt_idx,priority:2,sort:desc"`
}

func (SubmissionEventRecord) TableName() string { return "application_submission_events" }

// Schema returns the GORM models for migration.
func Schema() []any {
	return []any{&SubmitPreferenceRecord{}, &SubmissionAttemptRecord{}, &SubmissionEventRecord{}}
}

// SubmissionEvent is one entry of an attempt's status history.
type SubmissionEvent struct {
	EventID   string    `json:"event_id"`
	AttemptID string    `json:"attempt_id"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Submission is the candidate-facing attempt view.
type Submission struct {
	AttemptID      string            `json:"attempt_id"`
	OpportunityID  string            `json:"opportunity_id"`
	JobTitle       string            `json:"job_title"`
	Employer       string            `json:"employer,omitempty"`
	JobURL         string            `json:"job_url,omitempty"`
	JobSource      string            `json:"job_source,omitempty"`
	AdapterKey     string            `json:"adapter_key"`
	Mode           Mode              `json:"mode"`
	Status         AttemptStatus     `json:"status"`
	ApplicationID  string            `json:"application_id,omitempty"`
	Source         string            `json:"source,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	ConsentVersion string            `json:"consent_version,omitempty"`
	ConsentAt      *time.Time        `json:"consent_at,omitempty"`
	Result         map[string]any    `json:"result,omitempty"`
	Error          string            `json:"error,omitempty"`
	Replayed       bool              `json:"replayed,omitempty"`
	AdapterStatus  *SubmissionStatus `json:"adapter_status,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	Events         []SubmissionEvent `json:"events"`
}

// Store reads and writes preferences, attempts and status history.
type Store struct{ db *sql.DB }

// NewStore wraps a database handle.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// GetPreferences returns the candidate's preferences (default disabled).
func (s *Store) GetPreferences(ctx context.Context, candidateID string) (Preferences, error) {
	var (
		p  Preferences
		ca sql.NullTime
	)
	err := s.db.QueryRowContext(ctx, `
SELECT candidate_id, enabled, consent_version, consent_at, created_at, updated_at
FROM application_submit_preferences WHERE candidate_id = $1`, candidateID).
		Scan(&p.CandidateID, &p.Enabled, &p.ConsentVersion, &ca, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Preferences{CandidateID: candidateID}, nil
	}
	if err != nil {
		return Preferences{}, fmt.Errorf("applyengine: get preferences: %w", err)
	}
	if ca.Valid {
		t := ca.Time
		p.ConsentAt = &t
	}
	return p, nil
}

// SavePreferences upserts the candidate's opt-in/consent state.
func (s *Store) SavePreferences(ctx context.Context, p Preferences) (Preferences, error) {
	if p.CandidateID == "" {
		return Preferences{}, fmt.Errorf("%w: candidate_id required", ErrInvalidInput)
	}
	now := time.Now().UTC()
	var ca any
	if p.ConsentAt != nil {
		ca = p.ConsentAt.UTC()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO application_submit_preferences
  (candidate_id, enabled, consent_version, consent_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $5)
ON CONFLICT (candidate_id) DO UPDATE
   SET enabled = EXCLUDED.enabled,
       consent_version = EXCLUDED.consent_version,
       consent_at = EXCLUDED.consent_at,
       updated_at = EXCLUDED.updated_at`,
		p.CandidateID, p.Enabled, p.ConsentVersion, ca, now)
	if err != nil {
		return Preferences{}, fmt.Errorf("applyengine: save preferences: %w", err)
	}
	return s.GetPreferences(ctx, p.CandidateID)
}

const attemptCols = `attempt_id, candidate_id, idempotency_key, opportunity_id, job_title,
 employer, job_url, job_source, adapter_key, mode, status, application_id, source,
 consent_version, consent_at, request, result, error_text, created_at, updated_at`

func scanAttempt(row interface{ Scan(...any) error }) (*Submission, error) {
	var (
		a           Submission
		candidateID string
		status      string
		mode        string
		consentAt   sql.NullTime
		reqRaw      []byte
		resRaw      []byte
	)
	if err := row.Scan(&a.AttemptID, &candidateID, &a.IdempotencyKey, &a.OpportunityID, &a.JobTitle,
		&a.Employer, &a.JobURL, &a.JobSource, &a.AdapterKey, &mode, &status, &a.ApplicationID, &a.Source,
		&a.ConsentVersion, &consentAt, &reqRaw, &resRaw, &a.Error, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return nil, err
	}
	a.Mode = Mode(mode)
	a.Status = AttemptStatus(status)
	if consentAt.Valid {
		t := consentAt.Time
		a.ConsentAt = &t
	}
	if len(resRaw) > 0 {
		_ = json.Unmarshal(resRaw, &a.Result)
	}
	a.Events = []SubmissionEvent{}
	return &a, nil
}

func (s *Store) loadEvents(ctx context.Context, attemptID string) ([]SubmissionEvent, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT event_id, attempt_id, status, detail, created_at
FROM application_submission_events WHERE attempt_id = $1
ORDER BY created_at ASC, event_id ASC`, attemptID)
	if err != nil {
		return nil, fmt.Errorf("applyengine: list submission events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []SubmissionEvent{}
	for rows.Next() {
		var e SubmissionEvent
		if err := rows.Scan(&e.EventID, &e.AttemptID, &e.Status, &e.Detail, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("applyengine: scan submission event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AddEvent appends one status-history entry.
func (s *Store) AddEvent(ctx context.Context, candidateID, attemptID, status, detail string) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO application_submission_events (event_id, attempt_id, candidate_id, status, detail, created_at)
VALUES ($1, $2, $3, $4, $5, now())`,
		xid.New().String(), attemptID, candidateID, status, detail)
	if err != nil {
		return fmt.Errorf("applyengine: add submission event: %w", err)
	}
	return nil
}

// CreateAttempt inserts a pending attempt or returns the existing attempt for
// the same (candidate, idempotency_key).
func (s *Store) CreateAttempt(ctx context.Context, rec SubmissionAttemptRecord) (*Submission, bool, error) {
	if rec.Request == nil {
		rec.Request = json.RawMessage(`{}`)
	}
	if rec.Result == nil {
		rec.Result = json.RawMessage(`{}`)
	}
	if rec.Status == "" {
		rec.Status = string(StatusPending)
	}
	var id string
	err := s.db.QueryRowContext(ctx, `
INSERT INTO application_submission_attempts
  (attempt_id, candidate_id, idempotency_key, opportunity_id, job_title, employer, job_url,
   job_source, adapter_key, mode, status, application_id, source, consent_version, consent_at,
   request, result, error_text, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16::jsonb,$17::jsonb,$18,now(),now())
ON CONFLICT (candidate_id, idempotency_key) DO NOTHING
RETURNING attempt_id`,
		rec.AttemptID, rec.CandidateID, rec.IdempotencyKey, rec.OpportunityID, rec.JobTitle, rec.Employer,
		rec.JobURL, rec.JobSource, rec.AdapterKey, rec.Mode, rec.Status, rec.ApplicationID, rec.Source,
		rec.ConsentVersion, rec.ConsentAt, string(rec.Request), string(rec.Result), rec.ErrorText,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		existing, getErr := s.FindAttemptByKey(ctx, rec.CandidateID, rec.IdempotencyKey)
		if getErr != nil {
			return nil, false, getErr
		}
		existing.Replayed = true
		return existing, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("applyengine: create attempt: %w", err)
	}
	sub, err := s.GetAttempt(ctx, rec.CandidateID, id)
	if err != nil {
		return nil, false, err
	}
	return sub, true, nil
}

// FindAttemptByKey returns the attempt stored under an idempotency key.
func (s *Store) FindAttemptByKey(ctx context.Context, candidateID, key string) (*Submission, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+attemptCols+`
FROM application_submission_attempts
WHERE candidate_id = $1 AND idempotency_key = $2`, candidateID, key)
	sub, err := scanAttempt(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applyengine: find attempt: %w", err)
	}
	events, err := s.loadEvents(ctx, sub.AttemptID)
	if err != nil {
		return nil, err
	}
	sub.Events = events
	return sub, nil
}

// UpdateAttempt persists the final status/result of an attempt and appends a
// status-history event.
func (s *Store) UpdateAttempt(ctx context.Context, attemptID, status, applicationID, source, errText string, result map[string]any) error {
	var raw []byte
	if result != nil {
		raw, _ = json.Marshal(result)
	} else {
		raw = []byte(`{}`)
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE application_submission_attempts
   SET status = $2,
       application_id = CASE WHEN $3 <> '' THEN $3 ELSE application_id END,
       source = CASE WHEN $4 <> '' THEN $4 ELSE source END,
       result = $5::jsonb,
       error_text = $6,
       updated_at = now()
 WHERE attempt_id = $1`, attemptID, status, applicationID, source, string(raw), errText)
	if err != nil {
		return fmt.Errorf("applyengine: update attempt: %w", err)
	}
	return nil
}

// GetAttempt returns one candidate-owned attempt with its history.
func (s *Store) GetAttempt(ctx context.Context, candidateID, attemptID string) (*Submission, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+attemptCols+`
FROM application_submission_attempts
WHERE attempt_id = $1 AND candidate_id = $2`, attemptID, candidateID)
	sub, err := scanAttempt(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applyengine: get attempt: %w", err)
	}
	events, err := s.loadEvents(ctx, sub.AttemptID)
	if err != nil {
		return nil, err
	}
	sub.Events = events
	return sub, nil
}

// ListAttempts returns the candidate's attempts newest first with history.
func (s *Store) ListAttempts(ctx context.Context, candidateID string, limit int) ([]Submission, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+attemptCols+`
FROM application_submission_attempts
WHERE candidate_id = $1
ORDER BY created_at DESC, attempt_id ASC
LIMIT $2`, candidateID, limit)
	if err != nil {
		return nil, fmt.Errorf("applyengine: list attempts: %w", err)
	}
	var out []Submission
	for rows.Next() {
		sub, scanErr := scanAttempt(rows)
		if scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("applyengine: scan attempt: %w", scanErr)
		}
		out = append(out, *sub)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		evts, evErr := s.loadEvents(ctx, out[i].AttemptID)
		if evErr != nil {
			return nil, evErr
		}
		out[i].Events = evts
	}
	if out == nil {
		out = []Submission{}
	}
	return out, nil
}
