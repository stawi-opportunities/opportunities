package applications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ReminderStatus is the lifecycle state of a reminder.
type ReminderStatus string

const (
	ReminderPending   ReminderStatus = "pending"
	ReminderDone      ReminderStatus = "done"
	ReminderCancelled ReminderStatus = "cancelled"
	ReminderDismissed ReminderStatus = "dismissed"
)

// ReminderKind is what a reminder is for.
type ReminderKind string

const (
	ReminderKindFollowup  ReminderKind = "followup"
	ReminderKindInterview ReminderKind = "interview"
	ReminderKindDeadline  ReminderKind = "deadline"
)

// DeadlineReminderLead is how long before a real application deadline the
// deadline reminder is scheduled.
const DeadlineReminderLead = 24 * time.Hour

// MaxInterviewReminders is the maximum number of active reminders per interview.
const MaxInterviewReminders = 2

// Reminder is one row of the application_reminders table.
type Reminder struct {
	ReminderID     string
	ApplicationID  string
	DueAt          time.Time
	Status         ReminderStatus
	Kind           ReminderKind
	InterviewID    string
	Note           string
	SnoozedUntil   *time.Time
	LastNotifiedAt *time.Time
	StopReason     string
	OptInSource    string
	CompletedAt    *time.Time
	DeletedAt      *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// RemindersStore owns reads/writes against application_reminders.
type RemindersStore struct{ db *sql.DB }

// NewRemindersStore wraps the given handle.
func NewRemindersStore(db *sql.DB) *RemindersStore { return &RemindersStore{db: db} }

const reminderColumns = `reminder_id, application_id, due_at, status, kind, interview_id,
 COALESCE(note,''), snoozed_until, last_notified_at, stop_reason, opt_in_source,
 completed_at, deleted_at, created_at, updated_at`

func scanReminder(row rowScanner) (*Reminder, error) {
	var (
		r              Reminder
		status, kind   string
		snoozedUntil   sql.NullTime
		lastNotifiedAt sql.NullTime
		completedAt    sql.NullTime
		deletedAt      sql.NullTime
	)
	if err := row.Scan(&r.ReminderID, &r.ApplicationID, &r.DueAt, &status, &kind, &r.InterviewID,
		&r.Note, &snoozedUntil, &lastNotifiedAt, &r.StopReason, &r.OptInSource,
		&completedAt, &deletedAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	r.Status = ReminderStatus(status)
	r.Kind = ReminderKind(kind)
	if r.Kind == "" {
		r.Kind = ReminderKindFollowup
	}
	if snoozedUntil.Valid {
		t := snoozedUntil.Time
		r.SnoozedUntil = &t
	}
	if lastNotifiedAt.Valid {
		t := lastNotifiedAt.Time
		r.LastNotifiedAt = &t
	}
	if completedAt.Valid {
		t := completedAt.Time
		r.CompletedAt = &t
	}
	if deletedAt.Valid {
		t := deletedAt.Time
		r.DeletedAt = &t
	}
	return &r, nil
}

// Create inserts a new reminder and returns the persisted row.
// Status defaults to ReminderPending and Kind to followup when empty.
func (s *RemindersStore) Create(ctx context.Context, r Reminder) (*Reminder, error) {
	if r.Status == "" {
		r.Status = ReminderPending
	}
	if r.Kind == "" {
		r.Kind = ReminderKindFollowup
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("applications: create reminder begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO application_reminders
		   (reminder_id, application_id, due_at, status, kind, interview_id, note,
		    snoozed_until, last_notified_at, stop_reason, opt_in_source)
		 VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7,''), $8, $9, $10, $11)`,
		r.ReminderID, r.ApplicationID, r.DueAt, string(r.Status), string(r.Kind), r.InterviewID, r.Note,
		r.SnoozedUntil, r.LastNotifiedAt, r.StopReason, r.OptInSource)
	if err != nil {
		return nil, fmt.Errorf("applications: create reminder: %w", err)
	}
	if r.Status == ReminderPending {
		if _, err := insertOutbox(ctx, tx, reminderOutboxItem(r.ApplicationID, r.ReminderID, string(r.Kind), r.InterviewID, r.DueAt)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("applications: create reminder commit: %w", err)
	}
	return s.Get(ctx, r.ReminderID)
}

// Get returns the reminder by ID regardless of deleted_at.
func (s *RemindersStore) Get(ctx context.Context, reminderID string) (*Reminder, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+reminderColumns+` FROM application_reminders WHERE reminder_id = $1`, reminderID)
	r, err := scanReminder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get reminder: %w", err)
	}
	return r, nil
}

// ReminderPatch carries the fields Update will write. nil means "leave unchanged."
type ReminderPatch struct {
	DueAt          *time.Time
	Status         *ReminderStatus
	Note           *string
	SnoozedUntil   *time.Time
	LastNotifiedAt *time.Time
	StopReason     *string
	OptInSource    *string
}

// Update applies a partial patch to a non-deleted reminder.
// Transitioning to ReminderDone automatically sets completed_at.
func (s *RemindersStore) Update(ctx context.Context, reminderID string, p ReminderPatch) (*Reminder, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("applications: update reminder begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := getReminderWith(ctx, tx, reminderID)
	if err != nil {
		return nil, err
	}
	if cur.DeletedAt != nil {
		return nil, ErrNotFound
	}
	dueAt := cur.DueAt
	if p.DueAt != nil {
		dueAt = *p.DueAt
	}
	status := cur.Status
	if p.Status != nil {
		status = *p.Status
	}
	note := cur.Note
	if p.Note != nil {
		note = *p.Note
	}
	snoozedUntil := cur.SnoozedUntil
	if p.SnoozedUntil != nil {
		t := *p.SnoozedUntil
		snoozedUntil = &t
	}
	lastNotifiedAt := cur.LastNotifiedAt
	if p.LastNotifiedAt != nil {
		t := *p.LastNotifiedAt
		lastNotifiedAt = &t
	}
	stopReason := cur.StopReason
	if p.StopReason != nil {
		stopReason = *p.StopReason
	}
	optInSource := cur.OptInSource
	if p.OptInSource != nil {
		optInSource = *p.OptInSource
	}
	var completedAt any
	if status == ReminderDone {
		if cur.CompletedAt != nil {
			completedAt = *cur.CompletedAt
		} else {
			completedAt = time.Now().UTC()
		}
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE application_reminders
		    SET due_at = $1, status = $2, note = NULLIF($3,''),
		        snoozed_until = $4, last_notified_at = $5, stop_reason = $6,
		        opt_in_source = $7, completed_at = $8, updated_at = now()
		  WHERE reminder_id = $9`,
		dueAt, string(status), note, snoozedUntil, lastNotifiedAt, stopReason,
		optInSource, completedAt, reminderID)
	if err != nil {
		return nil, fmt.Errorf("applications: update reminder: %w", err)
	}
	switch {
	case status != ReminderPending:
		if _, err := suppressOutboxByReminder(ctx, tx, reminderID, string(status)); err != nil {
			return nil, err
		}
	case cur.Status != ReminderPending || !dueAt.Equal(cur.DueAt):
		// Snoozed/rescheduled or reactivated: the old scheduled reminder
		// delivery is superseded; queue the new due occurrence.
		if _, err := suppressOutboxByReminder(ctx, tx, reminderID, "superseded"); err != nil {
			return nil, err
		}
		if _, err := insertOutbox(ctx, tx, reminderOutboxItem(cur.ApplicationID, reminderID, string(cur.Kind), cur.InterviewID, dueAt)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("applications: update reminder commit: %w", err)
	}
	return s.Get(ctx, reminderID)
}

func getReminderWith(ctx context.Context, q sqlQueryer, reminderID string) (*Reminder, error) {
	row := q.QueryRowContext(ctx,
		`SELECT `+reminderColumns+` FROM application_reminders WHERE reminder_id = $1`, reminderID)
	r, err := scanReminder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get reminder: %w", err)
	}
	return r, nil
}

// SoftDelete marks the reminder deleted without removing the row.
func (s *RemindersStore) SoftDelete(ctx context.Context, reminderID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("applications: soft-delete reminder begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE application_reminders SET deleted_at = now(), updated_at = now()
		  WHERE reminder_id = $1 AND deleted_at IS NULL`, reminderID)
	if err != nil {
		return fmt.Errorf("applications: soft-delete reminder: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	if _, err := suppressOutboxByReminder(ctx, tx, reminderID, "deleted"); err != nil {
		return err
	}
	return tx.Commit()
}

// ListActiveByApplication returns non-deleted reminders for an application,
// pending first by due_at, then finished ones.
func (s *RemindersStore) ListActiveByApplication(ctx context.Context, applicationID string) ([]Reminder, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+reminderColumns+`
		   FROM application_reminders
		  WHERE application_id = $1 AND deleted_at IS NULL
		  ORDER BY CASE WHEN status = 'pending' THEN 0 ELSE 1 END, due_at ASC, reminder_id ASC`, applicationID)
	if err != nil {
		return nil, fmt.Errorf("applications: list reminders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Reminder, 0)
	for rows.Next() {
		r, scanErr := scanReminder(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan reminder: %w", scanErr)
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// ListPendingByApplication returns pending, non-deleted reminders due soonest first.
func (s *RemindersStore) ListPendingByApplication(ctx context.Context, applicationID string) ([]Reminder, error) {
	all, err := s.ListActiveByApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	out := make([]Reminder, 0, len(all))
	for _, r := range all {
		if r.Status == ReminderPending {
			out = append(out, r)
		}
	}
	return out, nil
}

// HasPendingFollowup reports whether an application already has a pending
// follow-up reminder.
func (s *RemindersStore) HasPendingFollowup(ctx context.Context, applicationID string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM application_reminders
		 WHERE application_id = $1 AND kind = 'followup' AND status = 'pending' AND deleted_at IS NULL)`,
		applicationID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("applications: check pending followup: %w", err)
	}
	return exists, nil
}

// CountActiveInterviewReminders counts pending, non-deleted reminders tied to
// one interview.
func (s *RemindersStore) CountActiveInterviewReminders(ctx context.Context, interviewID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM application_reminders
		  WHERE interview_id = $1 AND kind = 'interview' AND status = 'pending' AND deleted_at IS NULL`,
		interviewID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("applications: count interview reminders: %w", err)
	}
	return n, nil
}

// CancelPendingFollowups stops every pending follow-up reminder for an
// application (for example after a stage change, a response, hiring,
// rejection or withdrawal). It returns how many rows changed.
func (s *RemindersStore) CancelPendingFollowups(ctx context.Context, applicationID, reason string) (int, error) {
	return s.cancelPending(ctx,
		`application_id = $1 AND kind = 'followup'`, []any{applicationID}, reason)
}

// CancelPendingByKind stops pending reminders of one kind for an application.
func (s *RemindersStore) CancelPendingByKind(ctx context.Context, applicationID string, kind ReminderKind, reason string) (int, error) {
	return s.cancelPending(ctx,
		`application_id = $1 AND kind = $2`, []any{applicationID, string(kind)}, reason)
}

// CancelPendingInterviewReminders stops every pending reminder for an interview.
func (s *RemindersStore) CancelPendingInterviewReminders(ctx context.Context, interviewID, reason string) (int, error) {
	return s.cancelPending(ctx,
		`interview_id = $1 AND kind = 'interview'`, []any{interviewID}, reason)
}

// CancelPendingByApplication stops every pending reminder (follow-up and
// interview) for an application and suppresses their scheduled delivery.
func (s *RemindersStore) CancelPendingByApplication(ctx context.Context, applicationID, reason string) (int, error) {
	n, err := s.cancelPending(ctx, `application_id = $1`, []any{applicationID}, reason)
	if err != nil {
		return n, err
	}
	if _, err := suppressOutboxForApplicationReminders(ctx, s.db, applicationID, reason); err != nil {
		return n, err
	}
	return n, nil
}

func (s *RemindersStore) cancelPending(ctx context.Context, where string, args []any, reason string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("applications: cancel reminders begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	queryArgs := append(append([]any{}, args...), reason)
	rows, err := tx.QueryContext(ctx, `
UPDATE application_reminders
   SET status = 'cancelled', stop_reason = $`+fmt.Sprint(len(queryArgs))+`, updated_at = now()
 WHERE deleted_at IS NULL AND status = 'pending' AND `+where+`
RETURNING reminder_id`, queryArgs...)
	if err != nil {
		return 0, fmt.Errorf("applications: cancel reminders: %w", err)
	}
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("applications: scan cancelled reminder: %w", scanErr)
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		if _, err := suppressOutboxByReminder(ctx, tx, id, reason); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("applications: cancel reminders commit: %w", err)
	}
	return len(ids), nil
}

// MarkNotified records that a reminder notification was delivered. It does
// not change the reminder's pending lifecycle or schedule another delivery.
func (s *RemindersStore) MarkNotified(ctx context.Context, reminderID string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE application_reminders SET last_notified_at = $2, updated_at = now() WHERE reminder_id = $1`,
		reminderID, at.UTC())
	if err != nil {
		return fmt.Errorf("applications: mark reminder notified: %w", err)
	}
	return nil
}

// DefaultReminderSettings returns the settings a candidate has before opting in.
func DefaultReminderSettings(candidateID string) ReminderSettingsRecord {
	return ReminderSettingsRecord{CandidateID: candidateID, FollowupDelayDays: 7}
}

// GetSettings returns the candidate's reminder settings, or defaults when the
// candidate never chose. It never writes.
func (s *RemindersStore) GetSettings(ctx context.Context, candidateID string) (*ReminderSettingsRecord, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT candidate_id, followup_opt_in, interview_opt_in, deadline_opt_in, followup_delay_days, created_at, updated_at
		   FROM candidate_reminder_settings WHERE candidate_id = $1`, candidateID)
	var r ReminderSettingsRecord
	err := row.Scan(&r.CandidateID, &r.FollowupOptIn, &r.InterviewOptIn, &r.DeadlineOptIn, &r.FollowupDelayDays, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		d := DefaultReminderSettings(candidateID)
		return &d, nil
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get reminder settings: %w", err)
	}
	if r.FollowupDelayDays <= 0 {
		r.FollowupDelayDays = 7
	}
	return &r, nil
}

// UpsertSettings writes the candidate's reminder opt-ins and returns the row.
func (s *RemindersStore) UpsertSettings(ctx context.Context, r ReminderSettingsRecord) (*ReminderSettingsRecord, error) {
	if r.FollowupDelayDays <= 0 {
		r.FollowupDelayDays = 7
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO candidate_reminder_settings
		   (candidate_id, followup_opt_in, interview_opt_in, deadline_opt_in, followup_delay_days)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (candidate_id) DO UPDATE SET
		   followup_opt_in = EXCLUDED.followup_opt_in,
		   interview_opt_in = EXCLUDED.interview_opt_in,
		   deadline_opt_in = EXCLUDED.deadline_opt_in,
		   followup_delay_days = EXCLUDED.followup_delay_days,
		   updated_at = now()`,
		r.CandidateID, r.FollowupOptIn, r.InterviewOptIn, r.DeadlineOptIn, r.FollowupDelayDays)
	if err != nil {
		return nil, fmt.Errorf("applications: upsert reminder settings: %w", err)
	}
	return s.GetSettings(ctx, r.CandidateID)
}

// DeadlineReminderID is the deterministic id for one application deadline's
// reminder, so scheduling the same real deadline again is idempotent.
func DeadlineReminderID(applicationID string, deadline time.Time) string {
	return fmt.Sprintf("deadline:%s:%d", applicationID, deadline.UTC().Unix())
}

// DeadlineReminderDue returns when a real future deadline should be reminded
// about. Deadlines that already passed are not eligible.
func DeadlineReminderDue(deadline, now time.Time) (time.Time, bool) {
	if deadline.IsZero() || !deadline.After(now) {
		return time.Time{}, false
	}
	due := deadline.UTC().Add(-DeadlineReminderLead)
	if !due.After(now.UTC()) {
		due = now.UTC()
	}
	return due, true
}

// EnsureDeadlineReminder schedules at most one deadline reminder for an
// application/deadline pair through the existing reminder + outbox path.
// inserted is false when the deterministic reminder already existed.
func (s *RemindersStore) EnsureDeadlineReminder(ctx context.Context, applicationID string, deadline, now time.Time) (*Reminder, bool, error) {
	due, ok := DeadlineReminderDue(deadline, now)
	if !ok {
		return nil, false, nil
	}
	reminderID := DeadlineReminderID(applicationID, deadline)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("applications: ensure deadline reminder begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO application_reminders
		   (reminder_id, application_id, due_at, status, kind, interview_id, note,
		    snoozed_until, last_notified_at, stop_reason, opt_in_source)
		 VALUES ($1, $2, $3, 'pending', $4, '', $5, NULL, NULL, '', $6)
		 ON CONFLICT (reminder_id) DO NOTHING`,
		reminderID, applicationID, due, string(ReminderKindDeadline),
		"Application deadline: "+deadline.UTC().Format("Mon, 2 Jan 2006 15:04 MST"), "deadline_reminder")
	if err != nil {
		return nil, false, fmt.Errorf("applications: ensure deadline reminder: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, false, fmt.Errorf("applications: ensure deadline reminder rows: %w", err)
	}
	if affected == 0 {
		existing, getErr := getReminderWith(ctx, tx, reminderID)
		if getErr != nil {
			return nil, false, getErr
		}
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("applications: ensure deadline reminder commit: %w", err)
		}
		return existing, false, nil
	}
	if _, err := insertOutbox(ctx, tx, reminderOutboxItem(applicationID, reminderID, string(ReminderKindDeadline), "", due)); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("applications: ensure deadline reminder commit: %w", err)
	}
	rem, err := s.Get(ctx, reminderID)
	if err != nil {
		return nil, false, err
	}
	return rem, true, nil
}
