package candidatestore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CV structure job states. Reserved, queued and running all read as
// "processing" to clients.
const (
	// CVStructureReserved: recorded by the upload, cv-extract not yet
	// published. A reserved job never supersedes an older one.
	CVStructureReserved = "reserved"
	// CVStructureProcessing: enqueued on cv-extract, not yet claimed.
	CVStructureProcessing = "processing"
	// CVStructureRunning: claimed by a consumer, heartbeating UpdatedAt.
	CVStructureRunning = "running"
	CVStructureDone    = "done"
	CVStructureFailed  = "failed"
)

// Error codes recorded on failed jobs that the store itself interprets.
const (
	// CVJobEnqueueFailed marks a job whose cv-extract message was never
	// published. It does not count against the upload limit and is not
	// reported as the candidate's CV state.
	CVJobEnqueueFailed = "enqueue_failed"
	// CVJobTimeout marks a job the reaper failed. A late success may still
	// overwrite it.
	CVJobTimeout = "timeout"
)

// CVStructureJobRecord tracks the AI sectioning of one CV upload. The
// upload creates it as processing once the CV text is extracted and
// returns; the cv-extract consumer claims it (running, heartbeat on
// UpdatedAt) and finishes it. Rows also back the per-candidate upload
// rate limit.
type CVStructureJobRecord struct {
	domain.BaseModel
	// The (candidate_id, created_at DESC) index serves the rate-limit count
	// and the latest-job read; created_at lives in BaseModel, hence the
	// expression.
	CandidateID string `gorm:"type:text;not null;index:cv_structure_jobs_candidate_created_idx,expression:candidate_id\\, created_at DESC"`
	CVVersion   int    `gorm:"not null;default:0"`
	// Status is processing | running | done | failed. The partial index
	// keeps the reaper's scan to open jobs.
	Status    string `gorm:"type:varchar(16);not null;default:reserved;index:cv_structure_jobs_open_idx,where:status IN ('reserved'\\, 'processing'\\, 'running')"`
	StartedAt *time.Time
	Attempts  int `gorm:"not null;default:0"`
	// FilledFields lists the profile fields the merge filled (done only).
	FilledFields pq.StringArray `gorm:"type:text[];not null;default:'{}'"`
	// ErrorCode is the failure code (failed only).
	ErrorCode string `gorm:"type:text;not null;default:''"`
	// PublishedAt is when the downstream cv-improve / cv-embed messages
	// were published after a successful sectioning; nil until then, so a
	// redelivery after done knows whether improve still has to go out.
	PublishedAt *time.Time
}

func (CVStructureJobRecord) TableName() string { return "cv_structure_jobs" }

// CVUploadAttemptRecord is one CV upload attempt, recorded before any
// document parsing. It backs a looser per-candidate attempt limit that
// also counts unreadable and hostile files, which never get a job.
type CVUploadAttemptRecord struct {
	domain.BaseModel
	CandidateID string `gorm:"type:text;not null;index:cv_upload_attempts_candidate_created_idx,expression:candidate_id\\, created_at DESC"`
}

func (CVUploadAttemptRecord) TableName() string { return "cv_upload_attempts" }

// Schema returns the tables this package owns, for AutoMigrate.
func Schema() []any {
	return []any{&CVStructureJobRecord{}, &CVUploadAttemptRecord{}, &CVFixesRecord{}}
}

// reservedGrace is how long a reserved job may wait for MarkQueued before
// LatestReported treats it as queued.
const reservedGrace = 30 * time.Second

var (
	// ErrCVStructureJobNotFound reports that no such job exists.
	ErrCVStructureJobNotFound = errors.New("candidatestore: cv structure job not found")
	// ErrCVUploadRateLimited reports that Reserve found the candidate at
	// their upload limit.
	ErrCVUploadRateLimited = errors.New("candidatestore: cv upload rate limit reached")
)

// CVJobRepository stores CV structure jobs.
type CVJobRepository interface {
	// RecordAttempt atomically checks the candidate's attempt limit
	// (limit attempts since `since`; limit <= 0 disables it) and records
	// one more attempt. It runs before the document is parsed.
	RecordAttempt(ctx context.Context, candidateID string, limit int, since time.Time) error
	// Reserve atomically checks the candidate's upload limit (limit uploads
	// since `since`; limit <= 0 disables it) and records a reserved job.
	Reserve(ctx context.Context, candidateID string, limit int, since time.Time) (string, error)
	// MarkQueued moves a reserved job to processing once its cv-extract
	// message is published.
	MarkQueued(ctx context.Context, id string) error
	// MarkPublished records that the downstream stages were published.
	MarkPublished(ctx context.Context, id string) error
	SetVersion(ctx context.Context, id string, cvVersion int) error
	// Claim moves a job to running for a consumer. It claims a processing
	// job, a running job whose heartbeat is older than staleBefore (its
	// consumer died), or one the reaper timed out. It returns the job and
	// whether this call claimed it.
	Claim(ctx context.Context, id string, staleBefore time.Time) (*CVStructureJobRecord, bool, error)
	// Heartbeat refreshes a running job's UpdatedAt.
	Heartbeat(ctx context.Context, id string) error
	// Release returns a running job to processing after a retryable
	// failure, so the redelivery can claim it at once.
	Release(ctx context.Context, id string) error
	// Finish moves an open (or timed-out) job to done or failed. A job
	// already done or failed for another reason is left alone; the bool
	// reports whether this call finished it.
	Finish(ctx context.Context, id, status string, filled []string, errorCode string) (bool, error)
	Get(ctx context.Context, id string) (*CVStructureJobRecord, error)
	// LatestReported returns the candidate's newest job that reached the
	// queue (not reserved, not enqueue_failed), counting a reserved job
	// older than reservedGrace as queued, for status reads. It reads the
	// primary.
	LatestReported(ctx context.Context, candidateID string) (*CVStructureJobRecord, error)
	// LatestQueued returns the candidate's newest job known to be on the
	// queue (never a reserved one, however old: its enqueue may still
	// fail). Supersession decisions use it.
	LatestQueued(ctx context.Context, candidateID string) (*CVStructureJobRecord, error)
	// Reap fails up to limit running jobs whose heartbeat is older than
	// heartbeatBefore and processing jobs created before queuedBefore.
	Reap(ctx context.Context, heartbeatBefore, queuedBefore time.Time, limit int) (int64, error)
	// Purge deletes up to limit finished jobs last updated before `before`,
	// and up to limit upload attempts older than it; it returns the rows
	// deleted.
	Purge(ctx context.Context, before time.Time, limit int) (int64, error)
}

type cvJobRepository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewCVJobRepository returns the gorm-backed CVJobRepository.
func NewCVJobRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) CVJobRepository {
	return &cvJobRepository{db: db}
}

// lockCandidate serialises one candidate's limit checks for the rest of
// the transaction: N parallel uploads cannot all pass a count.
func lockCandidate(tx *gorm.DB, scope, candidateID string) error {
	if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, scope+":"+candidateID).Error; err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	return nil
}

func (r *cvJobRepository) RecordAttempt(ctx context.Context, candidateID string, limit int, since time.Time) error {
	err := r.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCandidate(tx, "cv_upload_attempts", candidateID); err != nil {
			return err
		}
		if limit > 0 {
			var n int64
			if err := tx.Model(&CVUploadAttemptRecord{}).
				Where("candidate_id = ? AND created_at >= ?", candidateID, since).Count(&n).Error; err != nil {
				return fmt.Errorf("count: %w", err)
			}
			if n >= int64(limit) {
				return ErrCVUploadRateLimited
			}
		}
		return tx.Create(&CVUploadAttemptRecord{CandidateID: candidateID}).Error
	})
	if errors.Is(err, ErrCVUploadRateLimited) {
		return err
	}
	if err != nil {
		return fmt.Errorf("candidatestore: record cv upload attempt: %w", err)
	}
	return nil
}

func (r *cvJobRepository) Reserve(ctx context.Context, candidateID string, limit int, since time.Time) (string, error) {
	job := &CVStructureJobRecord{CandidateID: candidateID, Status: CVStructureReserved, FilledFields: pq.StringArray{}}
	err := r.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCandidate(tx, "cv_structure_jobs", candidateID); err != nil {
			return err
		}
		if limit > 0 {
			var n int64
			if err := tx.Model(&CVStructureJobRecord{}).
				Where("candidate_id = ? AND created_at >= ? AND error_code <> ?", candidateID, since, CVJobEnqueueFailed).
				Count(&n).Error; err != nil {
				return fmt.Errorf("count: %w", err)
			}
			if n >= int64(limit) {
				return ErrCVUploadRateLimited
			}
		}
		return tx.Create(job).Error
	})
	if errors.Is(err, ErrCVUploadRateLimited) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("candidatestore: reserve cv structure job: %w", err)
	}
	return job.ID, nil
}

func (r *cvJobRepository) MarkQueued(ctx context.Context, id string) error {
	err := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).
		Where("id = ? AND status = ?", id, CVStructureReserved).
		Updates(map[string]any{"status": CVStructureProcessing, "updated_at": gorm.Expr("now()")}).Error
	if err != nil {
		return fmt.Errorf("candidatestore: mark cv structure job queued: %w", err)
	}
	return nil
}

func (r *cvJobRepository) MarkPublished(ctx context.Context, id string) error {
	err := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).
		Where("id = ?", id).Update("published_at", gorm.Expr("now()")).Error
	if err != nil {
		return fmt.Errorf("candidatestore: mark cv structure job published: %w", err)
	}
	return nil
}

func (r *cvJobRepository) SetVersion(ctx context.Context, id string, cvVersion int) error {
	err := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).Where("id = ?", id).
		Updates(map[string]any{"cv_version": cvVersion, "updated_at": gorm.Expr("now()")}).Error
	if err != nil {
		return fmt.Errorf("candidatestore: set cv structure job version: %w", err)
	}
	return nil
}

func (r *cvJobRepository) Claim(ctx context.Context, id string, staleBefore time.Time) (*CVStructureJobRecord, bool, error) {
	res := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).
		Where(`id = ? AND (status IN (?, ?) OR (status = ? AND updated_at < ?) OR (status = ? AND error_code = ?))`,
			id, CVStructureReserved, CVStructureProcessing, CVStructureRunning, staleBefore, CVStructureFailed, CVJobTimeout).
		Updates(map[string]any{
			"status":     CVStructureRunning,
			"error_code": "",
			"started_at": gorm.Expr("now()"),
			"updated_at": gorm.Expr("now()"),
			"attempts":   gorm.Expr("attempts + 1"),
		})
	if res.Error != nil {
		return nil, false, fmt.Errorf("candidatestore: claim cv structure job: %w", res.Error)
	}
	job, err := r.Get(ctx, id)
	if err != nil {
		return nil, false, err
	}
	return job, res.RowsAffected == 1, nil
}

func (r *cvJobRepository) Heartbeat(ctx context.Context, id string) error {
	err := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).
		Where("id = ? AND status = ?", id, CVStructureRunning).
		Update("updated_at", gorm.Expr("now()")).Error
	if err != nil {
		return fmt.Errorf("candidatestore: heartbeat cv structure job: %w", err)
	}
	return nil
}

func (r *cvJobRepository) Release(ctx context.Context, id string) error {
	err := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).
		Where("id = ? AND status = ?", id, CVStructureRunning).
		Updates(map[string]any{"status": CVStructureProcessing, "updated_at": gorm.Expr("now()")}).Error
	if err != nil {
		return fmt.Errorf("candidatestore: release cv structure job: %w", err)
	}
	return nil
}

func (r *cvJobRepository) Finish(ctx context.Context, id, status string, filled []string, errorCode string) (bool, error) {
	if status != CVStructureDone && status != CVStructureFailed {
		return false, fmt.Errorf("candidatestore: finish cv structure job: invalid status %q", status)
	}
	if filled == nil {
		filled = []string{}
	}
	res := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).
		Where("id = ? AND (status IN (?, ?, ?) OR (status = ? AND error_code = ?))",
			id, CVStructureReserved, CVStructureProcessing, CVStructureRunning, CVStructureFailed, CVJobTimeout).
		Updates(map[string]any{
			"status":        status,
			"filled_fields": pq.StringArray(filled),
			"error_code":    errorCode,
			"updated_at":    gorm.Expr("now()"),
		})
	if res.Error != nil {
		return false, fmt.Errorf("candidatestore: finish cv structure job: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (r *cvJobRepository) Get(ctx context.Context, id string) (*CVStructureJobRecord, error) {
	var job CVStructureJobRecord
	// The primary: callers act on the state they read (claims, redelivery).
	err := r.db(ctx, false).WithContext(ctx).Where("id = ?", id).First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCVStructureJobNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("candidatestore: read cv structure job: %w", err)
	}
	return &job, nil
}

func (r *cvJobRepository) LatestReported(ctx context.Context, candidateID string) (*CVStructureJobRecord, error) {
	var job CVStructureJobRecord
	// A reserved job older than reservedGrace almost certainly reached
	// the queue but failed to be marked queued; report it rather than
	// leave a client waiting on an older job.
	err := r.db(ctx, false).WithContext(ctx).
		Where("candidate_id = ? AND error_code <> ? AND (status <> ? OR created_at < ?)",
			candidateID, CVJobEnqueueFailed, CVStructureReserved, time.Now().Add(-reservedGrace)).
		Order("created_at DESC, id DESC").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCVStructureJobNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("candidatestore: read latest cv structure job: %w", err)
	}
	return &job, nil
}

func (r *cvJobRepository) LatestQueued(ctx context.Context, candidateID string) (*CVStructureJobRecord, error) {
	var job CVStructureJobRecord
	err := r.db(ctx, false).WithContext(ctx).
		Where("candidate_id = ? AND status <> ? AND error_code <> ?", candidateID, CVStructureReserved, CVJobEnqueueFailed).
		Order("created_at DESC, id DESC").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCVStructureJobNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("candidatestore: read latest queued cv structure job: %w", err)
	}
	return &job, nil
}

func (r *cvJobRepository) Reap(ctx context.Context, heartbeatBefore, queuedBefore time.Time, limit int) (int64, error) {
	// A fresh session per statement: a reused gorm chain keeps the first
	// statement's model and conditions.
	stale := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).Select("id").
		Where("(status = ? AND updated_at < ?) OR (status IN (?, ?) AND created_at < ?)",
			CVStructureRunning, heartbeatBefore, CVStructureReserved, CVStructureProcessing, queuedBefore).
		Order("created_at").Limit(limit)
	res := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).
		Where("id IN (?)", stale).
		Updates(map[string]any{"status": CVStructureFailed, "error_code": CVJobTimeout, "updated_at": gorm.Expr("now()")})
	if res.Error != nil {
		return 0, fmt.Errorf("candidatestore: reap cv structure jobs: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *cvJobRepository) Purge(ctx context.Context, before time.Time, limit int) (int64, error) {
	// A fresh session per statement: a reused gorm chain keeps the first
	// statement's model and conditions.
	jobIDs := r.db(ctx, false).WithContext(ctx).Model(&CVStructureJobRecord{}).Unscoped().Select("id").
		Where("status IN (?, ?) AND updated_at < ?", CVStructureDone, CVStructureFailed, before).
		Order("created_at").Limit(limit)
	jobs := r.db(ctx, false).WithContext(ctx).Unscoped().
		Where("id IN (?)", jobIDs).
		Delete(&CVStructureJobRecord{})
	if jobs.Error != nil {
		return 0, fmt.Errorf("candidatestore: purge cv structure jobs: %w", jobs.Error)
	}
	attemptIDs := r.db(ctx, false).WithContext(ctx).Model(&CVUploadAttemptRecord{}).Unscoped().Select("id").
		Where("created_at < ?", before).
		Order("created_at").Limit(limit)
	attempts := r.db(ctx, false).WithContext(ctx).Unscoped().
		Where("id IN (?)", attemptIDs).
		Delete(&CVUploadAttemptRecord{})
	if attempts.Error != nil {
		return jobs.RowsAffected, fmt.Errorf("candidatestore: purge cv upload attempts: %w", attempts.Error)
	}
	return jobs.RowsAffected + attempts.RowsAffected, nil
}
