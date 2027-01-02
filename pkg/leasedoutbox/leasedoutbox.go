// Package leasedoutbox implements the delivery lease shared by the
// transactional outbox tables (ats_outbox, cal_sync_outbox).
//
// A row is pending until a sender claims it: the claim sets status
// 'sending', a claim token and a lease, and counts the attempt, in one
// statement that concurrent senders (and pods) cannot both win: the
// conditional update rechecks the delivery predicate at commit time. The
// holder renews the lease right before it
// delivers each row, and only the holder can mark the row sent or failed. A
// failed row waits for its backoff (next_attempt_at); a row whose holder
// died is reclaimed when its lease expires, unless it used up the attempt
// ceiling, in which case it fails.
//
// The table must have the columns status, claim_token, lease_until,
// next_attempt_at, attempts, created_at, modified_at, version, deleted_at.
package leasedoutbox

import (
	"errors"
	"fmt"
	"reflect"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/backoff"
)

// Status values.
const (
	Pending = "pending"
	Sending = "sending"
	Sent    = "sent"
	Failed  = "failed"
)

// ErrNotHeld means the row is not held by the caller (not sending, another
// claim token, or gone).
var ErrNotHeld = errors.New("outbox row is not held by this sender")

// Table is one outbox table.
type Table struct {
	Name        string
	MaxAttempts int
	// OnExhausted are extra column updates for a row the claim fails
	// because its holder died after the last attempt (e.g. dropping a
	// credential from the payload once delivery is final). MarkSent and
	// MarkFailed take theirs from the caller.
	OnExhausted map[string]any
}

func seconds(d time.Duration) float64 { return d.Seconds() }

// Claim leases up to limit deliverable rows (pending and due, or sending
// with an expired lease) to token and scans them into dest. Expired rows
// that already used the attempt ceiling are failed instead.
func (t Table) Claim(db *gorm.DB, token string, lease time.Duration, limit int, dest any) error {
	exhausted := map[string]any{
		"status": Failed, "claim_token": "", "lease_until": nil,
		"modified_at": gorm.Expr("now()"), "version": gorm.Expr("version + 1"),
	}
	for k, v := range t.OnExhausted {
		exhausted[k] = v
	}
	if err := db.Table(t.Name).
		Where("deleted_at IS NULL AND status = ? AND lease_until < now() AND attempts >= ?", Sending, t.MaxAttempts).
		Updates(exhausted).Error; err != nil {
		return fmt.Errorf("outbox %s: fail exhausted leases: %w", t.Name, err)
	}
	claim := fmt.Sprintf(`
WITH due AS (
	SELECT id FROM %[1]s
	WHERE deleted_at IS NULL AND attempts < @max
	  AND ((status = '%[3]s' AND (next_attempt_at IS NULL OR next_attempt_at <= now()))
	    OR (status = '%[2]s' AND lease_until < now()))
	ORDER BY created_at
	LIMIT @limit
)
UPDATE %[1]s AS target SET
	status = '%[2]s',
	claim_token = @token,
	lease_until = now() + make_interval(secs => @lease),
	attempts = target.attempts + 1,
	modified_at = now(),
	version = target.version + 1
FROM due
WHERE target.id = due.id
  AND target.deleted_at IS NULL AND target.attempts < @max
  AND ((target.status = '%[3]s' AND (target.next_attempt_at IS NULL OR target.next_attempt_at <= now()))
    OR (target.status = '%[2]s' AND target.lease_until < now()))
RETURNING target.*`, t.Name, Sending, Pending)
	if limit <= 0 {
		return nil
	}
	v := reflect.ValueOf(dest)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("outbox %s: claim destination must be a pointer to a slice", t.Name)
	}
	slice := reflect.MakeSlice(v.Elem().Type(), 0, limit)
	remaining := limit
	for attempt := 0; remaining > 0 && attempt < 1000; attempt++ {
		batchPtr := reflect.New(slice.Type())
		err := db.Raw(claim, map[string]any{
			"token": token, "lease": seconds(lease), "limit": remaining, "max": t.MaxAttempts,
		}).Scan(batchPtr.Interface()).Error
		if err != nil {
			return fmt.Errorf("outbox %s: claim: %w", t.Name, err)
		}
		batch := batchPtr.Elem()
		if batch.Len() > 0 {
			slice = reflect.AppendSlice(slice, batch)
			break
		}
		var due int64
		err = db.Table(t.Name).
			Where("deleted_at IS NULL AND attempts < ?", t.MaxAttempts).
			Where("((status = ? AND (next_attempt_at IS NULL OR next_attempt_at <= now())) OR (status = ? AND lease_until < now()))",
				Pending, Sending).
			Count(&due).Error
		if err != nil {
			return fmt.Errorf("outbox %s: claim: %w", t.Name, err)
		}
		if due == 0 {
			break
		}
	}
	v.Elem().Set(slice)
	return nil
}

// LeaseUntil returns the database's now() + lease, for a row created
// already leased (so every lease is on the database clock).
func LeaseUntil(db *gorm.DB, lease time.Duration) (time.Time, error) {
	var until time.Time
	err := db.Raw(`SELECT now() + make_interval(secs => ?)`, seconds(lease)).Scan(&until).Error
	return until, err
}

// Renew extends the caller's lease on one row. Call it right before
// delivering the row: ErrNotHeld means another sender reclaimed it, and the
// caller must skip it.
func (t Table) Renew(db *gorm.DB, id, token string, lease time.Duration) error {
	q := fmt.Sprintf(`UPDATE %s SET lease_until = now() + make_interval(secs => @lease)
WHERE id = @id AND deleted_at IS NULL AND status = '%s' AND claim_token = @token AND claim_token <> ''`, t.Name, Sending)
	res := db.Exec(q, map[string]any{"lease": seconds(lease), "id": id, "token": token})
	return t.held(res, id)
}

// MarkSent closes a row the caller holds.
func (t Table) MarkSent(db *gorm.DB, id, token string, extra map[string]any) error {
	values := map[string]any{"status": Sent, "next_attempt_at": nil}
	for k, v := range extra {
		values[k] = v
	}
	return t.release(db, id, token, values)
}

// MarkFailed returns a held row to pending, due after retryAfter, or fails
// it once the claims have used up the attempt ceiling.
func (t Table) MarkFailed(db *gorm.DB, id, token string, retryAfter time.Duration, extra map[string]any) error {
	values := map[string]any{
		"status":          gorm.Expr("CASE WHEN attempts >= ? THEN ? ELSE ? END", t.MaxAttempts, Failed, Pending),
		"next_attempt_at": gorm.Expr("now() + make_interval(secs => ?)", seconds(retryAfter)),
	}
	for k, v := range extra {
		values[k] = v
	}
	return t.release(db, id, token, values)
}

// Defer returns a held row to pending, due after retryAfter, and gives back
// the attempt its claim counted: the row was not tried (it waits for
// something outside the delivery, e.g. configuration), so waiting never
// uses up the attempt ceiling.
func (t Table) Defer(db *gorm.DB, id, token string, retryAfter time.Duration) error {
	return t.release(db, id, token, map[string]any{
		"status":          Pending,
		"attempts":        gorm.Expr("GREATEST(attempts - 1, 0)"),
		"next_attempt_at": gorm.Expr("now() + make_interval(secs => ?)", seconds(retryAfter)),
	})
}

// Backoff is the delay before the retry that follows attempts: about
// base * 2^(attempts-1), capped at limit, with jitter so rows that failed
// together (one peer outage) do not come due together. It waits at least
// half the exponential delay and never longer than limit.
func Backoff(base, limit time.Duration, attempts int) time.Duration {
	return backoff.Jittered(base, limit, attempts)
}

// release updates a held row through Table, never Model(&Struct{}): Frame's
// data.BaseModel.BeforeSave gives an empty model a fresh id and GORM adds it
// to the WHERE clause, so a Model-based update matched no row.
func (t Table) release(db *gorm.DB, id, token string, values map[string]any) error {
	values["claim_token"] = ""
	values["lease_until"] = nil
	values["modified_at"] = gorm.Expr("now()")
	values["version"] = gorm.Expr("version + 1")
	res := db.Table(t.Name).
		Where("id = ? AND deleted_at IS NULL AND status = ? AND claim_token = ? AND claim_token <> ''", id, Sending, token).
		Updates(values)
	return t.held(res, id)
}

func (t Table) held(res *gorm.DB, id string) error {
	if res.Error != nil {
		return fmt.Errorf("outbox %s: update %s: %w", t.Name, id, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("outbox %s %s: %w", t.Name, id, ErrNotHeld)
	}
	return nil
}
