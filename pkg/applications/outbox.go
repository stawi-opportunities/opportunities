package applications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Outbox kinds. Reminder rows are scheduled at the reminder's due time;
// job_closed is emitted once by the closure sweep; interview_invite is the
// connected-email interview notice; hear_back_prompt is the one-time
// "did you hear back?" prompt for silent external applications.
const (
	OutboxKindReminderDue       = "reminder_due"
	OutboxKindInterviewReminder = "interview_reminder"
	OutboxKindInterviewInvite   = "interview_invite"
	OutboxKindDeadlineReminder  = "deadline_reminder"
	OutboxKindHearBackPrompt    = "hear_back_prompt"
	OutboxKindJobClosed         = "job_closed"
)

// Outbox statuses. pending/sending/sent/failed are delivery states;
// suppressed is a terminal decision (opted out, reminder done/dismissed,
// interview cancelled, terminal application stage, job closure superseding
// pending reminders). Settled rows are cleaned up after retention.
const (
	OutboxStatusPending    = "pending"
	OutboxStatusSending    = "sending"
	OutboxStatusSent       = "sent"
	OutboxStatusFailed     = "failed"
	OutboxStatusSuppressed = "suppressed"
)

// ErrOutboxNotHeld means a worker tried to update a row it no longer leases.
var ErrOutboxNotHeld = errors.New("applications: outbox row is not held by this sender")

// OutboxItem is one candidate notification queued for delivery.
type OutboxItem struct {
	ID            string
	CandidateID   string
	ApplicationID string
	ReminderID    string
	InterviewID   string
	Kind          string
	DedupeKey     string
	Payload       json.RawMessage
	Status        string
	Outcome       string
	Attempts      int
	ClaimToken    string
	LeaseUntil    *time.Time
	NextAttemptAt *time.Time
	LastError     string
	CreatedAt     time.Time
	ModifiedAt    time.Time
	Version       int
}

// OutboxStore owns application_notification_outbox.
type OutboxStore struct{ db *sql.DB }

// NewOutboxStore wraps the given handle.
func NewOutboxStore(db *sql.DB) *OutboxStore { return &OutboxStore{db: db} }

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type sqlQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const outboxColumns = `id, candidate_id, application_id, reminder_id, interview_id, kind,
 dedupe_key, payload, status, outcome, attempts, claim_token, lease_until,
 next_attempt_at, last_error, created_at, modified_at, version`

func scanOutbox(row rowScanner) (*OutboxItem, error) {
	var (
		o       OutboxItem
		payload []byte
		lease   sql.NullTime
		next    sql.NullTime
	)
	if err := row.Scan(&o.ID, &o.CandidateID, &o.ApplicationID, &o.ReminderID, &o.InterviewID, &o.Kind,
		&o.DedupeKey, &payload, &o.Status, &o.Outcome, &o.Attempts, &o.ClaimToken, &lease,
		&next, &o.LastError, &o.CreatedAt, &o.ModifiedAt, &o.Version); err != nil {
		return nil, err
	}
	o.Payload = json.RawMessage(payload)
	if lease.Valid {
		t := lease.Time
		o.LeaseUntil = &t
	}
	if next.Valid {
		t := next.Time
		o.NextAttemptAt = &t
	}
	return &o, nil
}

// ReminderDedupeKey identifies one reminder due occurrence. Snoozing or
// rescheduling changes the key, so a new notification may be queued while the
// old one is suppressed.
func ReminderDedupeKey(reminderID string, dueAt time.Time) string {
	return fmt.Sprintf("reminder:%s:%d", reminderID, dueAt.UTC().Truncate(time.Microsecond).UnixMicro())
}

// InterviewInviteDedupeKey identifies one interview invitation notice. It is
// stable per linked application and interview event revision: a rescheduled
// interview (a new event_time) gets a new key, while duplicate detections of
// the same event (or messages in the same thread without an event time) share
// one key and enqueue at most one notice.
func InterviewInviteDedupeKey(applicationID string, eventTime *time.Time, threadID, signalID string) string {
	app := strings.TrimSpace(applicationID)
	var revision string
	switch {
	case eventTime != nil && !eventTime.IsZero():
		revision = "at:" + strconv.FormatInt(eventTime.UTC().Truncate(time.Microsecond).UnixMicro(), 10)
	case strings.TrimSpace(threadID) != "":
		revision = "thread:" + strings.TrimSpace(threadID)
	default:
		revision = "signal:" + strings.TrimSpace(signalID)
	}
	return "interview_invite:" + app + ":" + revision
}

func insertOutbox(ctx context.Context, exec sqlExecer, item OutboxItem) (bool, error) {
	if item.Kind == "" || item.DedupeKey == "" {
		return false, errors.New("applications: outbox kind and dedupe key are required")
	}
	if item.ID == "" {
		item.ID = NewID()
	}
	if len(item.Payload) == 0 {
		item.Payload = json.RawMessage(`{}`)
	}
	if item.Status == "" {
		item.Status = OutboxStatusPending
	}
	res, err := exec.ExecContext(ctx, `
INSERT INTO application_notification_outbox
  (id, candidate_id, application_id, reminder_id, interview_id, kind, dedupe_key,
   payload, status, next_attempt_at)
SELECT $1, COALESCE(NULLIF($2, ''), (SELECT candidate_id FROM applications WHERE application_id = $3), ''), $3, $4, $5,
       $6, $7, $8::jsonb, $9, $10
ON CONFLICT (dedupe_key) DO NOTHING`,
		item.ID, item.CandidateID, item.ApplicationID, item.ReminderID, item.InterviewID,
		item.Kind, item.DedupeKey, string(item.Payload), item.Status, item.NextAttemptAt)
	if err != nil {
		return false, fmt.Errorf("applications: enqueue outbox: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("applications: enqueue outbox rows: %w", err)
	}
	return n > 0, nil
}

// Enqueue inserts an outbox row idempotently (dedupe_key unique).
func (s *OutboxStore) Enqueue(ctx context.Context, item OutboxItem) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("applications: outbox database not configured")
	}
	return insertOutbox(ctx, s.db, item)
}

// EnqueueTx inserts an outbox row in the caller's transaction.
func (s *OutboxStore) EnqueueTx(ctx context.Context, tx *sql.Tx, item OutboxItem) (bool, error) {
	if s == nil {
		return false, errors.New("applications: outbox database not configured")
	}
	return insertOutbox(ctx, tx, item)
}

// Get returns one outbox row by ID.
func (s *OutboxStore) Get(ctx context.Context, id string) (*OutboxItem, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("applications: outbox database not configured")
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+outboxColumns+` FROM application_notification_outbox WHERE id = $1`, id)
	o, err := scanOutbox(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get outbox item: %w", err)
	}
	return o, nil
}

func suppressOutboxByReminder(ctx context.Context, exec sqlExecer, reminderID, outcome string) (int64, error) {
	res, err := exec.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'suppressed', outcome = $2, claim_token = '', lease_until = NULL,
       modified_at = now(), version = version + 1
 WHERE deleted_at IS NULL AND status = 'pending' AND reminder_id = $1`, reminderID, outcome)
	if err != nil {
		return 0, fmt.Errorf("applications: suppress reminder outbox: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// SuppressByReminder marks pending rows for a reminder suppressed.
func (s *OutboxStore) SuppressByReminder(ctx context.Context, reminderID, outcome string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("applications: outbox database not configured")
	}
	return suppressOutboxByReminder(ctx, s.db, reminderID, outcome)
}

// SuppressByApplication marks pending reminder rows for an application
// suppressed (for example when the job closes or the application ends).
func (s *OutboxStore) SuppressByApplication(ctx context.Context, applicationID, outcome string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("applications: outbox database not configured")
	}
	return suppressOutboxForApplicationReminders(ctx, s.db, applicationID, outcome)
}

func suppressOutboxForApplicationReminders(ctx context.Context, exec sqlExecer, applicationID, outcome string) (int64, error) {
	res, err := exec.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'suppressed', outcome = $2, claim_token = '', lease_until = NULL,
       modified_at = now(), version = version + 1
 WHERE deleted_at IS NULL AND status = 'pending' AND application_id = $1
   AND kind IN ('`+OutboxKindReminderDue+`', '`+OutboxKindInterviewReminder+`', '`+OutboxKindDeadlineReminder+`', '`+OutboxKindHearBackPrompt+`')`,
		applicationID, outcome)
	if err != nil {
		return 0, fmt.Errorf("applications: suppress application outbox: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// SuppressPendingHearBackByCandidate suppresses queued one-time hear-back
// prompts when a candidate opts out of follow-up reminders. Ownership is
// enforced by matching candidate_id and external source rows directly.
func (s *OutboxStore) SuppressPendingHearBackByCandidate(ctx context.Context, candidateID, outcome string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("applications: outbox database not configured")
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'suppressed', outcome = $2, claim_token = '', lease_until = NULL,
       next_attempt_at = NULL, modified_at = now(), version = version + 1
 WHERE deleted_at IS NULL AND status = 'pending' AND candidate_id = $1
   AND kind = '`+OutboxKindHearBackPrompt+`'`, candidateID, outcome)
	if err != nil {
		return 0, fmt.Errorf("applications: suppress hear-back prompts: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// EnqueueHearBackPrompts queues one bounded "did you hear back?" prompt for
// confirmed external applications that have been silent for the candidate's
// follow-up delay and have no ATS/employer event or linked email evidence.
// DedupeKey makes the prompt one-time per application; delivery re-checks
// evidence and opt-in before sending.
func (s *OutboxStore) EnqueueHearBackPrompts(ctx context.Context, now time.Time, limit int) (int, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("applications: outbox database not configured")
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT a.application_id, a.candidate_id
FROM applications a
JOIN candidate_reminder_settings s ON s.candidate_id = a.candidate_id
LEFT JOIN application_outcome_states st ON st.application_id = a.application_id
WHERE a.source = 'external'
  AND a.status = 'submitted'
  AND (a.submission_confirmed_at IS NOT NULL OR a.submitted_at IS NOT NULL)
  AND COALESCE(NULLIF(a.seeker_stage, ''), 'applied') = 'applied'
  AND COALESCE(a.metadata->>'job_closed_at', '') = ''
  AND a.last_employer_event_at IS NULL
  AND s.followup_opt_in = true
  AND COALESCE(a.submitted_at, a.submission_confirmed_at)
      + (GREATEST(COALESCE(s.followup_delay_days, 7), 1) * interval '1 day') <= $1
  AND COALESCE(st.current_outcome, '') IN ('', 'applied')
  AND NOT EXISTS (
    SELECT 1 FROM application_outcome_events e
     WHERE e.application_id = a.application_id
       AND (e.verification IN ('ats_reported', 'platform_confirmed', 'corroborated',
                               'email_detected', 'email_confirmed')
            OR e.event_type = 'employer_milestone'
            OR e.event_type = 'job_closed'
            OR e.outcome NOT IN ('', 'applied'))
  )
  AND NOT EXISTS (
    SELECT 1 FROM email_application_signals sig
     WHERE sig.candidate_id = a.candidate_id
       AND sig.application_id = a.application_id
       AND sig.status IN ('suggested', 'confirmed')
  )
ORDER BY COALESCE(a.submitted_at, a.submission_confirmed_at) ASC, a.application_id ASC
LIMIT $2`, now.UTC(), limit)
	if err != nil {
		return 0, fmt.Errorf("applications: list silent external applications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type target struct{ appID, candidateID string }
	var targets []target
	for rows.Next() {
		var t target
		if scanErr := rows.Scan(&t.appID, &t.candidateID); scanErr != nil {
			return 0, fmt.Errorf("applications: scan silent application: %w", scanErr)
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	enqueued := 0
	for _, t := range targets {
		payload, _ := json.Marshal(map[string]any{"application_id": t.appID})
		due := now.UTC()
		inserted, insertErr := insertOutbox(ctx, s.db, OutboxItem{
			ApplicationID: t.appID,
			CandidateID:   t.candidateID,
			Kind:          OutboxKindHearBackPrompt,
			DedupeKey:     "hear_back:" + t.appID,
			Payload:       payload,
			Status:        OutboxStatusPending,
			NextAttemptAt: &due,
		})
		if insertErr != nil {
			return enqueued, insertErr
		}
		if inserted {
			enqueued++
		}
	}
	return enqueued, nil
}

// ClaimDue leases up to limit due rows to token. Concurrent workers cannot
// claim the same row: each claim is a conditional state transition that
// rechecks the due predicate at commit time, so a row another worker moved
// to sending no longer matches and is left to its new holder.
func (s *OutboxStore) ClaimDue(ctx context.Context, token string, lease time.Duration, limit, maxAttempts int) ([]OutboxItem, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("applications: outbox database not configured")
	}
	if limit <= 0 {
		limit = 10
	}
	if maxAttempts <= 0 {
		maxAttempts = 8
	}
	if _, err := s.db.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'failed', outcome = CASE WHEN outcome = '' THEN 'attempts_exhausted' ELSE outcome END,
       claim_token = '', lease_until = NULL, modified_at = now(), version = version + 1
 WHERE deleted_at IS NULL AND status = 'sending' AND lease_until < now() AND attempts >= $1`, maxAttempts); err != nil {
		return nil, fmt.Errorf("applications: fail exhausted outbox rows: %w", err)
	}
	out := make([]OutboxItem, 0, limit)
	for len(out) < limit {
		rows, err := s.db.QueryContext(ctx, `
WITH due AS (
  SELECT id FROM application_notification_outbox
   WHERE deleted_at IS NULL AND attempts < $4
     AND ((status = 'pending' AND (next_attempt_at IS NULL OR next_attempt_at <= now()))
       OR (status = 'sending' AND lease_until < now()))
   ORDER BY created_at ASC, id ASC
   LIMIT $3
)
UPDATE application_notification_outbox o
   SET status = 'sending', claim_token = $1, lease_until = now() + make_interval(secs => $2),
       attempts = attempts + 1, modified_at = now(), version = version + 1
  FROM due
 WHERE o.id = due.id
   AND o.deleted_at IS NULL AND o.attempts < $4
   AND ((o.status = 'pending' AND (o.next_attempt_at IS NULL OR o.next_attempt_at <= now()))
     OR (o.status = 'sending' AND o.lease_until < now()))
RETURNING `+prefixedOutboxColumns("o"), token, lease.Seconds(), limit-len(out), maxAttempts)
		if err != nil {
			return nil, fmt.Errorf("applications: claim outbox: %w", err)
		}
		batch := 0
		for rows.Next() {
			o, scanErr := scanOutbox(rows)
			if scanErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("applications: scan outbox claim: %w", scanErr)
			}
			out = append(out, *o)
			batch++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("applications: claim outbox: %w", err)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("applications: claim outbox: %w", err)
		}
		if batch > 0 {
			break
		}
		var due bool
		err = s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM application_notification_outbox
   WHERE deleted_at IS NULL AND attempts < $1
     AND ((status = 'pending' AND (next_attempt_at IS NULL OR next_attempt_at <= now()))
       OR (status = 'sending' AND lease_until < now())))`, maxAttempts).Scan(&due)
		if err != nil {
			return nil, fmt.Errorf("applications: claim outbox: %w", err)
		}
		if !due {
			break
		}
	}
	return out, nil
}

func prefixedOutboxColumns(alias string) string {
	return alias + `.id, ` + alias + `.candidate_id, ` + alias + `.application_id, ` + alias + `.reminder_id,
	` + alias + `.interview_id, ` + alias + `.kind, ` + alias + `.dedupe_key, ` + alias + `.payload,
	` + alias + `.status, ` + alias + `.outcome, ` + alias + `.attempts, ` + alias + `.claim_token,
	` + alias + `.lease_until, ` + alias + `.next_attempt_at, ` + alias + `.last_error,
	` + alias + `.created_at, ` + alias + `.modified_at, ` + alias + `.version`
}

func (s *OutboxStore) requireHeld(ctx context.Context, res sql.Result, id string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("applications: outbox rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrOutboxNotHeld, id)
	}
	return nil
}

// Renew extends a held lease. ErrOutboxNotHeld means another worker owns it.
func (s *OutboxStore) Renew(ctx context.Context, id, token string, lease time.Duration) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET lease_until = now() + make_interval(secs => $3)
 WHERE id = $1 AND deleted_at IS NULL AND status = 'sending' AND claim_token = $2 AND claim_token <> ''`,
		id, token, lease.Seconds())
	if err != nil {
		return fmt.Errorf("applications: renew outbox lease: %w", err)
	}
	return s.requireHeld(ctx, res, id)
}

// MarkSent closes a held row as delivered.
func (s *OutboxStore) MarkSent(ctx context.Context, id, token string) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'sent', outcome = 'delivered', claim_token = '', lease_until = NULL,
       next_attempt_at = NULL, last_error = '', modified_at = now(), version = version + 1
 WHERE id = $1 AND deleted_at IS NULL AND status = 'sending' AND claim_token = $2 AND claim_token <> ''`,
		id, token)
	if err != nil {
		return fmt.Errorf("applications: mark outbox sent: %w", err)
	}
	return s.requireHeld(ctx, res, id)
}

// MarkFailed returns a held row to pending after retryAfter, or fails it once
// maxAttempts is reached. A failed send is retried with backoff and never
// loops forever.
func (s *OutboxStore) MarkFailed(ctx context.Context, id, token string, retryAfter time.Duration, maxAttempts int, errMsg string) error {
	if maxAttempts <= 0 {
		maxAttempts = 8
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = CASE WHEN attempts >= $4 THEN 'failed' ELSE 'pending' END,
       outcome = CASE WHEN attempts >= $4 THEN 'attempts_exhausted' ELSE outcome END,
       next_attempt_at = now() + make_interval(secs => $3),
       last_error = $5, claim_token = '', lease_until = NULL,
       modified_at = now(), version = version + 1
 WHERE id = $1 AND deleted_at IS NULL AND status = 'sending' AND claim_token = $2 AND claim_token <> ''`,
		id, token, retryAfter.Seconds(), maxAttempts, errMsg)
	if err != nil {
		return fmt.Errorf("applications: mark outbox failed: %w", err)
	}
	return s.requireHeld(ctx, res, id)
}

// Defer returns a held row to pending without consuming an attempt (for
// example quiet-hours deferral) and sets its next attempt.
func (s *OutboxStore) Defer(ctx context.Context, id, token string, retryAfter time.Duration) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'pending', attempts = GREATEST(attempts - 1, 0),
       next_attempt_at = now() + make_interval(secs => $3),
       claim_token = '', lease_until = NULL, modified_at = now(), version = version + 1
 WHERE id = $1 AND deleted_at IS NULL AND status = 'sending' AND claim_token = $2 AND claim_token <> ''`,
		id, token, retryAfter.Seconds())
	if err != nil {
		return fmt.Errorf("applications: defer outbox row: %w", err)
	}
	return s.requireHeld(ctx, res, id)
}

// SuppressHeld closes a held row as suppressed with an outcome reason.
func (s *OutboxStore) SuppressHeld(ctx context.Context, id, token, outcome string) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE application_notification_outbox
   SET status = 'suppressed', outcome = $3, claim_token = '', lease_until = NULL,
       next_attempt_at = NULL, modified_at = now(), version = version + 1
 WHERE id = $1 AND deleted_at IS NULL AND status = 'sending' AND claim_token = $2 AND claim_token <> ''`,
		id, token, outcome)
	if err != nil {
		return fmt.Errorf("applications: suppress held outbox row: %w", err)
	}
	return s.requireHeld(ctx, res, id)
}

// EnqueueDueReminders self-heals scheduling: any pending reminder that has no
// outbox row for its current due time is enqueued (bounded). New and updated
// reminders are enqueued transactionally by RemindersStore; this catches rows
// created before the outbox existed or missing after an interrupted write.
func (s *OutboxStore) EnqueueDueReminders(ctx context.Context, now time.Time, limit int) (int, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("applications: outbox database not configured")
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT r.reminder_id, r.application_id, r.due_at, r.kind, r.interview_id, COALESCE(a.candidate_id, '')
FROM application_reminders r
JOIN applications a ON a.application_id = r.application_id
WHERE r.deleted_at IS NULL AND r.status = 'pending' AND r.due_at <= $1
  AND (r.last_notified_at IS NULL OR r.last_notified_at < r.due_at)
ORDER BY r.due_at ASC, r.reminder_id ASC
LIMIT $2`, now, limit)
	if err != nil {
		return 0, fmt.Errorf("applications: list due reminders for outbox: %w", err)
	}
	defer func() { _ = rows.Close() }()
	enqueued := 0
	for rows.Next() {
		var (
			reminderID, applicationID, kind, interviewID, candidateID string
			dueAt                                                     time.Time
		)
		if scanErr := rows.Scan(&reminderID, &applicationID, &dueAt, &kind, &interviewID, &candidateID); scanErr != nil {
			return enqueued, fmt.Errorf("applications: scan due reminder: %w", scanErr)
		}
		item := reminderOutboxItem(applicationID, reminderID, kind, interviewID, dueAt)
		inserted, insertErr := insertOutbox(ctx, s.db, item)
		if insertErr != nil {
			return enqueued, insertErr
		}
		if inserted {
			enqueued++
		}
	}
	return enqueued, rows.Err()
}

func reminderOutboxItem(applicationID, reminderID, kind, interviewID string, dueAt time.Time) OutboxItem {
	outKind := OutboxKindReminderDue
	switch ReminderKind(kind) {
	case ReminderKindInterview:
		outKind = OutboxKindInterviewReminder
	case ReminderKindDeadline:
		outKind = OutboxKindDeadlineReminder
	}
	payload, _ := json.Marshal(map[string]any{
		"application_id": applicationID,
		"reminder_id":    reminderID,
		"kind":           kind,
	})
	due := dueAt.UTC()
	return OutboxItem{
		ID:            NewID(),
		ApplicationID: applicationID,
		ReminderID:    reminderID,
		InterviewID:   interviewID,
		Kind:          outKind,
		DedupeKey:     ReminderDedupeKey(reminderID, due),
		Payload:       payload,
		Status:        OutboxStatusPending,
		NextAttemptAt: &due,
	}
}

// Cleanup removes settled rows older than retention.
func (s *OutboxStore) Cleanup(ctx context.Context, retention time.Duration) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("applications: outbox database not configured")
	}
	res, err := s.db.ExecContext(ctx, `
DELETE FROM application_notification_outbox
 WHERE status IN ('sent', 'failed', 'suppressed')
   AND modified_at < now() - make_interval(secs => $1)`, retention.Seconds())
	if err != nil {
		return 0, fmt.Errorf("applications: cleanup outbox: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
