package emailinsight

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotFound means the row does not exist for this candidate.
var ErrNotFound = errors.New("emailinsight: not found")

// ErrAlreadyRecorded means the mailbox message already produced a signal.
var ErrAlreadyRecorded = errors.New("emailinsight: signal already recorded")

// Store reads and writes Stawi CV's derived email insight rows. It uses
// explicit candidate predicates everywhere so one seeker cannot touch another's
// rows.
type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) UpsertWatch(ctx context.Context, w *MailboxWatch) error {
	if s == nil || s.db == nil {
		return errors.New("emailinsight: database not configured")
	}
	if strings.TrimSpace(w.ID) == "" {
		return errors.New("emailinsight: watch id required")
	}
	now := w.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO email_mailbox_watches (
    id, candidate_id, connection_id, provider, address, status, event_cursor,
    next_poll_at, lease_until, last_polled_at, last_processed_at, last_error_code,
    created_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NULL,$9,$10,$11,$12,$13)
ON CONFLICT (candidate_id, connection_id) DO UPDATE SET
    provider = EXCLUDED.provider,
    address = EXCLUDED.address,
    status = EXCLUDED.status,
    next_poll_at = CASE WHEN email_mailbox_watches.status <> 'active' THEN EXCLUDED.next_poll_at ELSE email_mailbox_watches.next_poll_at END,
    last_error_code = CASE WHEN EXCLUDED.status = 'active' THEN '' ELSE email_mailbox_watches.last_error_code END,
    updated_at = EXCLUDED.updated_at`,
		w.ID, w.CandidateID, w.ConnectionID, w.Provider, w.Address, w.Status, w.EventCursor,
		timeOrZero(w.NextPollAt), timeOrNil(w.LastPolledAt), timeOrNil(w.LastProcessedAt), w.LastErrorCode,
		now, now,
	)
	if err != nil {
		return fmt.Errorf("emailinsight: upsert watch: %w", err)
	}
	return nil
}

func (s *Store) SetWatchStatus(ctx context.Context, candidateID, connectionID, status string, now time.Time) error {
	if s == nil || s.db == nil {
		return errors.New("emailinsight: database not configured")
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE email_mailbox_watches
SET status = $3, next_poll_at = $4, updated_at = $4
WHERE candidate_id = $1 AND connection_id = $2`,
		candidateID, connectionID, status, now)
	if err != nil {
		return fmt.Errorf("emailinsight: update watch status: %w", err)
	}
	return nil
}

// ClaimDueWatch leases one due active watch to this worker. Conditional updates
// make concurrent matching replicas safe: only one wins a lease.
func (s *Store) ClaimDueWatch(ctx context.Context, now time.Time, lease time.Duration) (*MailboxWatch, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, candidate_id, connection_id, provider, address, status, event_cursor,
       next_poll_at, last_polled_at, last_processed_at, last_error_code
FROM email_mailbox_watches
WHERE status = 'active'
  AND next_poll_at <= $1
  AND (lease_until IS NULL OR lease_until < $1)
ORDER BY next_poll_at ASC, created_at ASC
LIMIT 20`, now)
	if err != nil {
		return nil, fmt.Errorf("emailinsight: list due watches: %w", err)
	}
	var candidates []*MailboxWatch
	for rows.Next() {
		w := &MailboxWatch{}
		if scanErr := rows.Scan(
			&w.ID, &w.CandidateID, &w.ConnectionID, &w.Provider, &w.Address, &w.Status, &w.EventCursor,
			&w.NextPollAt, &w.LastPolledAt, &w.LastProcessedAt, &w.LastErrorCode,
		); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("emailinsight: scan due watch: %w", scanErr)
		}
		candidates = append(candidates, w)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("emailinsight: close due watches: %w", closeErr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("emailinsight: iterate due watches: %w", err)
	}
	leaseUntil := now.Add(lease)
	for _, w := range candidates {
		res, execErr := s.db.ExecContext(ctx, `
UPDATE email_mailbox_watches
SET lease_until = $3, updated_at = $1
WHERE id = $2 AND status = 'active' AND (lease_until IS NULL OR lease_until < $1)`,
			now, w.ID, leaseUntil)
		if execErr != nil {
			return nil, fmt.Errorf("emailinsight: claim watch: %w", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return nil, fmt.Errorf("emailinsight: claim watch rows: %w", rowsErr)
		}
		if affected == 1 {
			w.LeaseUntil = &leaseUntil
			return w, nil
		}
	}
	return nil, nil
}

// WatchStatus returns the candidate's local watch status for one mailbox
// connection, or ErrNotFound when no watch row exists.
func (s *Store) WatchStatus(ctx context.Context, candidateID, connectionID string) (string, error) {
	if s == nil || s.db == nil {
		return "", errors.New("emailinsight: database not configured")
	}
	var status string
	err := s.db.QueryRowContext(ctx, `
SELECT status FROM email_mailbox_watches
WHERE candidate_id = $1 AND connection_id = $2`, candidateID, connectionID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("emailinsight: load watch status: %w", err)
	}
	return status, nil
}

// WatchesForCandidate returns local watch rows for status reconciliation.
func (s *Store) WatchesForCandidate(ctx context.Context, candidateID string) ([]MailboxWatch, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, candidate_id, connection_id, provider, address, status, event_cursor,
       next_poll_at, lease_until, last_polled_at, last_processed_at, last_error_code
FROM email_mailbox_watches WHERE candidate_id = $1`, candidateID)
	if err != nil {
		return nil, fmt.Errorf("emailinsight: list watches: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]MailboxWatch, 0)
	for rows.Next() {
		var w MailboxWatch
		if scanErr := rows.Scan(&w.ID, &w.CandidateID, &w.ConnectionID, &w.Provider, &w.Address, &w.Status,
			&w.EventCursor, &w.NextPollAt, &w.LeaseUntil, &w.LastPolledAt, &w.LastProcessedAt, &w.LastErrorCode); scanErr != nil {
			return nil, fmt.Errorf("emailinsight: scan watch: %w", scanErr)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("emailinsight: iterate watches: %w", err)
	}
	return out, nil
}

func (s *Store) FinishWatch(ctx context.Context, id string, cursor int64, nextPollAt time.Time, lastErrorCode string, processed bool, now time.Time) error {
	if s == nil || s.db == nil {
		return errors.New("emailinsight: database not configured")
	}
	var processedAt any
	if processed {
		processedAt = now
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE email_mailbox_watches
SET event_cursor = $2,
    next_poll_at = $3,
    lease_until = NULL,
    last_polled_at = $4,
    last_processed_at = COALESCE($5, last_processed_at),
    last_error_code = $6,
    updated_at = $4
WHERE id = $1`, id, cursor, nextPollAt, now, processedAt, lastErrorCode)
	if err != nil {
		return fmt.Errorf("emailinsight: finish watch: %w", err)
	}
	return nil
}

// SignalByMessage finds an existing signal for a mailbox message. It is the
// idempotency check before fetching content or calling the model again.
func (s *Store) SignalByMessage(ctx context.Context, candidateID, connectionID, messageID string) (*Signal, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	row := s.db.QueryRowContext(ctx, `
SELECT id, candidate_id, connection_id, mailbox_message_id, thread_id, application_id,
       opportunity_id, signal_kind, confidence, stage_suggestion, employer, role,
       deadline, event_time, location, meeting_link, sender, sender_domain, sender_verified,
       link_method, link_confidence, link_evidence::text, excerpt, data_json, status,
       confirmation_source, received_at, confirmed_at, created_at, updated_at
FROM email_application_signals
WHERE candidate_id = $1 AND connection_id = $2 AND mailbox_message_id = $3`,
		candidateID, connectionID, messageID)
	sig, err := scanSignal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("emailinsight: load signal by message: %w", err)
	}
	return sig, nil
}

// InsertSignal stores a new signal idempotently. It returns inserted=false when
// the same candidate/connection/message already has a signal.
func (s *Store) InsertSignal(ctx context.Context, sig *Signal) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("emailinsight: database not configured")
	}
	now := sig.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if sig.UpdatedAt.IsZero() {
		sig.UpdatedAt = now
	}
	if strings.TrimSpace(sig.DataJSON) == "" {
		sig.DataJSON = "{}"
	}
	if strings.TrimSpace(sig.LinkEvidenceJSON) == "" {
		sig.LinkEvidenceJSON = "{}"
	}
	res, err := s.db.ExecContext(ctx, `
INSERT INTO email_application_signals (
    id, candidate_id, connection_id, mailbox_message_id, thread_id, application_id,
    opportunity_id, signal_kind, confidence, stage_suggestion, employer, role,
    deadline, event_time, location, meeting_link, sender, sender_domain, sender_verified,
    link_method, link_confidence, link_evidence, excerpt, data_json, status,
    confirmation_source, received_at, confirmed_at, created_at, updated_at
) VALUES (
    $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,
    $13,$14,$15,$16,$17,$18,$19,$20,$21,$22::jsonb,$23,$24,$25,$26,$27,$28,$29,$30
)
ON CONFLICT (candidate_id, connection_id, mailbox_message_id) DO NOTHING`,
		sig.ID, sig.CandidateID, sig.ConnectionID, sig.MailboxMessageID, sig.ThreadID, sig.ApplicationID,
		sig.OpportunityID, sig.SignalKind, sig.Confidence, sig.StageSuggestion, sig.Employer, sig.Role,
		timeOrNil(sig.Deadline), timeOrNil(sig.EventTime), sig.Location, sig.MeetingLink,
		sig.Sender, sig.SenderDomain, sig.SenderVerified, sig.LinkMethod, sig.LinkConfidence,
		sig.LinkEvidenceJSON, sig.Excerpt, sig.DataJSON,
		sig.Status, sig.ConfirmationSource, sig.ReceivedAt, timeOrNil(sig.ConfirmedAt), now, sig.UpdatedAt,
	)
	if err != nil {
		return false, fmt.Errorf("emailinsight: insert signal: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("emailinsight: insert signal rows: %w", err)
	}
	return affected > 0, nil
}

// UpdateSuggestedSignal refreshes a still-suggested signal after a
// message.updated event. Confirmed/ignored signals are history and stay put.
func (s *Store) UpdateSuggestedSignal(ctx context.Context, sig *Signal) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("emailinsight: database not configured")
	}
	now := time.Now().UTC()
	if strings.TrimSpace(sig.LinkEvidenceJSON) == "" {
		sig.LinkEvidenceJSON = "{}"
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE email_application_signals
SET thread_id = $3, application_id = $4, opportunity_id = $5, signal_kind = $6,
    confidence = $7, stage_suggestion = $8, employer = $9, role = $10,
    deadline = $11, event_time = $12, location = $13, meeting_link = $14,
    sender = $15, sender_domain = $16, sender_verified = $17,
    link_method = $18, link_confidence = $19, link_evidence = $20::jsonb,
    excerpt = $21, data_json = $22, received_at = $23, updated_at = $24
WHERE id = $1 AND candidate_id = $2 AND status = 'suggested'`,
		sig.ID, sig.CandidateID, sig.ThreadID, sig.ApplicationID, sig.OpportunityID, sig.SignalKind,
		sig.Confidence, sig.StageSuggestion, sig.Employer, sig.Role,
		timeOrNil(sig.Deadline), timeOrNil(sig.EventTime), sig.Location, sig.MeetingLink,
		sig.Sender, sig.SenderDomain, sig.SenderVerified, sig.LinkMethod, sig.LinkConfidence,
		sig.LinkEvidenceJSON, sig.Excerpt, sig.DataJSON, sig.ReceivedAt, now)
	if err != nil {
		return false, fmt.Errorf("emailinsight: update signal: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (s *Store) SignalByID(ctx context.Context, candidateID, id string) (*Signal, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	row := s.db.QueryRowContext(ctx, `
SELECT id, candidate_id, connection_id, mailbox_message_id, thread_id, application_id,
       opportunity_id, signal_kind, confidence, stage_suggestion, employer, role,
       deadline, event_time, location, meeting_link, sender, sender_domain, sender_verified,
       link_method, link_confidence, link_evidence::text, excerpt, data_json, status,
       confirmation_source, received_at, confirmed_at, created_at, updated_at
FROM email_application_signals
WHERE candidate_id = $1 AND id = $2`, candidateID, id)
	sig, err := scanSignal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("emailinsight: load signal: %w", err)
	}
	return sig, nil
}

func (s *Store) ListSignals(ctx context.Context, candidateID, status string, limit int) ([]Signal, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query := `
SELECT id, candidate_id, connection_id, mailbox_message_id, thread_id, application_id,
       opportunity_id, signal_kind, confidence, stage_suggestion, employer, role,
       deadline, event_time, location, meeting_link, sender, sender_domain, sender_verified,
       link_method, link_confidence, link_evidence::text, excerpt, data_json, status,
       confirmation_source, received_at, confirmed_at, created_at, updated_at
FROM email_application_signals
WHERE candidate_id = $1`
	args := []any{candidateID}
	if strings.TrimSpace(status) != "" {
		query += " AND status = $2"
		args = append(args, strings.TrimSpace(status))
	}
	query += fmt.Sprintf(" ORDER BY received_at DESC, created_at DESC LIMIT $%d", len(args)+1)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("emailinsight: list signals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Signal, 0, limit)
	for rows.Next() {
		sig, scanErr := scanSignal(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("emailinsight: scan signal: %w", scanErr)
		}
		out = append(out, *sig)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("emailinsight: iterate signals: %w", err)
	}
	return out, nil
}

// SetSignalStatus changes a suggested signal to confirmed or ignored. A
// signal someone already acted on keeps its state (idempotent confirmation).
func (s *Store) SetSignalStatus(ctx context.Context, candidateID, id, status, source string, now time.Time) (*Signal, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	var confirmedAt any
	if status == SignalStatusConfirmed {
		confirmedAt = now
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE email_application_signals
SET status = $3, confirmation_source = $4, confirmed_at = $5, updated_at = $6
WHERE candidate_id = $1 AND id = $2 AND status = 'suggested'`,
		candidateID, id, status, source, confirmedAt, now)
	if err != nil {
		return nil, fmt.Errorf("emailinsight: update signal status: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		sig, findErr := s.SignalByID(ctx, candidateID, id)
		if findErr != nil {
			return nil, findErr
		}
		if sig.Status == status {
			return sig, nil
		}
		return nil, ErrAlreadyRecorded
	}
	return s.SignalByID(ctx, candidateID, id)
}

// CorrectSignalStatus marks a suggested or confirmed signal as corrected by
// the candidate. Repeating the correction keeps the same state and returns the
// existing row; ignored or superseded signals cannot be corrected.
func (s *Store) CorrectSignalStatus(ctx context.Context, candidateID, id, source string, now time.Time) (*Signal, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE email_application_signals
SET status = 'corrected', confirmation_source = $3,
    confirmed_at = COALESCE(confirmed_at, $4), updated_at = $4
WHERE candidate_id = $1 AND id = $2 AND status IN ('suggested', 'confirmed')`,
		candidateID, id, source, now)
	if err != nil {
		return nil, fmt.Errorf("emailinsight: correct signal status: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		sig, findErr := s.SignalByID(ctx, candidateID, id)
		if findErr != nil {
			return nil, findErr
		}
		if sig.Status == SignalStatusCorrected {
			return sig, nil
		}
		return nil, ErrAlreadyRecorded
	}
	return s.SignalByID(ctx, candidateID, id)
}

// SupersedeMessageSignals marks suggested signals for a deleted/changed
// mailbox message as superseded while keeping confirmed history.
func (s *Store) SupersedeMessageSignals(ctx context.Context, candidateID, connectionID, messageID string, now time.Time) error {
	if s == nil || s.db == nil {
		return errors.New("emailinsight: database not configured")
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE email_application_signals
SET status = 'superseded', updated_at = $4
WHERE candidate_id = $1 AND connection_id = $2 AND mailbox_message_id = $3 AND status = 'suggested'`,
		candidateID, connectionID, messageID, now)
	if err != nil {
		return fmt.Errorf("emailinsight: supersede signals: %w", err)
	}
	return nil
}

// CandidateApplication is the minimal application card given to the email
// classifier and deterministic linker so it can ground application_id in the
// candidate's own tracker.
type CandidateApplication struct {
	ApplicationID string
	OpportunityID string
	SeekerStage   string
	Status        string
	Channel       string
	Source        string
	JobSource     string
	Title         string
	Employer      string
	JobURL        string
	ApplyURL      string
	AppliedAt     time.Time
}

// candidateApplicationColumns reads snapshot fields first, then the catalogue
// opportunity fallback. The application's own title/employer/URL are what the
// seeker applied to, which is what the deterministic linker compares against.
const candidateApplicationColumns = `
       a.application_id, a.opportunity_id, COALESCE(a.seeker_stage, ''), a.status,
       COALESCE(a.channel, ''), COALESCE(a.source, 'external'), COALESCE(a.job_source, ''),
       COALESCE(NULLIF(btrim(a.job_title), ''), o.title, ''),
       COALESCE(NULLIF(btrim(a.employer_name), ''), o.issuing_entity, ''),
       COALESCE(a.job_url, ''), COALESCE(o.apply_url, ''),
       COALESCE(a.submitted_at, a.created_at)`

func scanCandidateApplication(row rowScanner) (*CandidateApplication, error) {
	app := &CandidateApplication{}
	if err := row.Scan(&app.ApplicationID, &app.OpportunityID, &app.SeekerStage, &app.Status,
		&app.Channel, &app.Source, &app.JobSource, &app.Title, &app.Employer,
		&app.JobURL, &app.ApplyURL, &app.AppliedAt); err != nil {
		return nil, err
	}
	return app, nil
}

// ApplicationsForCandidate returns the candidate's applications with listing
// title/employer/URLs for grounded extraction and deterministic linking.
func (s *Store) ApplicationsForCandidate(ctx context.Context, candidateID string) ([]CandidateApplication, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT `+candidateApplicationColumns+`
FROM applications a
LEFT JOIN opportunities o ON o.canonical_id = a.opportunity_id
WHERE a.candidate_id = $1
ORDER BY COALESCE(a.submitted_at, a.created_at) DESC
LIMIT 80`, candidateID)
	if err != nil {
		return nil, fmt.Errorf("emailinsight: load candidate applications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]CandidateApplication, 0)
	for rows.Next() {
		app, scanErr := scanCandidateApplication(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("emailinsight: scan candidate application: %w", scanErr)
		}
		out = append(out, *app)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("emailinsight: iterate candidate applications: %w", err)
	}
	return out, nil
}

// ApplicationForCandidate resolves one application belonging to the candidate.
func (s *Store) ApplicationForCandidate(ctx context.Context, candidateID, applicationID string) (*CandidateApplication, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	row := s.db.QueryRowContext(ctx, `
SELECT `+candidateApplicationColumns+`
FROM applications a
LEFT JOIN opportunities o ON o.canonical_id = a.opportunity_id
WHERE a.candidate_id = $1 AND a.application_id = $2`, candidateID, applicationID)
	app, err := scanCandidateApplication(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("emailinsight: load candidate application: %w", err)
	}
	return app, nil
}

// ThreadLinkedApplications returns the distinct applications that earlier
// signals in the same candidate/connection thread were linked to. Thread
// continuity is scoped by candidate and connection so one seeker's thread ids
// can never link another's applications.
func (s *Store) ThreadLinkedApplications(ctx context.Context, candidateID, connectionID, threadID, excludeMessageID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("emailinsight: database not configured")
	}
	if strings.TrimSpace(threadID) == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT application_id
FROM email_application_signals
WHERE candidate_id = $1 AND connection_id = $2 AND thread_id = $3
  AND application_id <> '' AND mailbox_message_id <> $4
ORDER BY application_id
LIMIT 10`, candidateID, connectionID, strings.TrimSpace(threadID), excludeMessageID)
	if err != nil {
		return nil, fmt.Errorf("emailinsight: load thread application links: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var appID string
		if scanErr := rows.Scan(&appID); scanErr != nil {
			return nil, fmt.Errorf("emailinsight: scan thread application link: %w", scanErr)
		}
		out = append(out, appID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("emailinsight: iterate thread application links: %w", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSignal(row rowScanner) (*Signal, error) {
	sig := &Signal{}
	err := row.Scan(
		&sig.ID, &sig.CandidateID, &sig.ConnectionID, &sig.MailboxMessageID, &sig.ThreadID,
		&sig.ApplicationID, &sig.OpportunityID, &sig.SignalKind, &sig.Confidence,
		&sig.StageSuggestion, &sig.Employer, &sig.Role, &sig.Deadline, &sig.EventTime,
		&sig.Location, &sig.MeetingLink, &sig.Sender, &sig.SenderDomain, &sig.SenderVerified,
		&sig.LinkMethod, &sig.LinkConfidence, &sig.LinkEvidenceJSON,
		&sig.Excerpt, &sig.DataJSON, &sig.Status, &sig.ConfirmationSource, &sig.ReceivedAt,
		&sig.ConfirmedAt, &sig.CreatedAt, &sig.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return sig, nil
}

func timeOrNil(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC()
}

func timeOrZero(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t.UTC()
}

// DataJSONFor marshals classifier extra fields for storage.
func DataJSONFor(fields map[string]any) string {
	if len(fields) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
