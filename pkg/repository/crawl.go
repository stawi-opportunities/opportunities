package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/xid"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CrawlRepository manages the Postgres-backed crawl job lifecycle.
type CrawlRepository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewCrawlRepository creates a new CrawlRepository.
func NewCrawlRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *CrawlRepository {
	return &CrawlRepository{db: db}
}

// Create inserts a new crawl job record. Populates ID + ScheduledAt if either
// is zero — frame's BaseModel.BeforeCreate hook is absent on this composite-key
// model, so the repo carries that responsibility.
func (r *CrawlRepository) Create(ctx context.Context, job *domain.CrawlJob) error {
	if job.ID == "" {
		job.ID = xid.New().String()
	}
	if job.ScheduledAt.IsZero() {
		job.ScheduledAt = time.Now().UTC()
	}
	return r.db(ctx, false).Create(job).Error
}

// GetByIdempotencyKey returns the crawl job matching the unique key, or
// (nil, nil) if none exists. The unique index covers (idempotency_key,
// scheduled_at); the lookup is by idempotency_key alone because the
// scheduler stamps the same key for any redelivery of the same tick.
func (r *CrawlRepository) GetByIdempotencyKey(ctx context.Context, key string) (*domain.CrawlJob, error) {
	var job domain.CrawlJob
	err := r.db(ctx, true).
		Where("idempotency_key = ?", key).
		First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// Start marks a crawl job as running and records its start time.
func (r *CrawlRepository) Start(ctx context.Context, id string) error {
	now := time.Now().UTC()
	return r.db(ctx, false).
		Model(&domain.CrawlJob{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"status":     domain.CrawlRunning,
			"started_at": now,
		}).Error
}

// Finish records terminal state + per-run counts. Idempotent on subsequent
// calls (overwrites are intentional — a redelivery would replay with the
// same counts).
func (r *CrawlRepository) Finish(
	ctx context.Context,
	id string,
	status domain.CrawlJobStatus,
	jobsFound, jobsStored int,
	errorCode, errorMessage string,
) error {
	now := time.Now().UTC()
	return r.db(ctx, false).
		Model(&domain.CrawlJob{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"status":        status,
			"finished_at":   now,
			"jobs_found":    jobsFound,
			"jobs_stored":   jobsStored,
			"error_code":    errorCode,
			"error_message": errorMessage,
		}).Error
}

// CrawlJobSummary is the per-row projection /admin/crawl_jobs returns.
// Decoupled from domain.CrawlJob to keep the admin response stable.
type CrawlJobSummary struct {
	ID             string                `json:"id"`
	IdempotencyKey string                `json:"idempotency_key"`
	ScheduledAt    time.Time             `json:"scheduled_at"`
	StartedAt      *time.Time            `json:"started_at,omitempty"`
	FinishedAt     *time.Time            `json:"finished_at,omitempty"`
	Status         domain.CrawlJobStatus `json:"status"`
	JobsFound      int                   `json:"jobs_found"`
	JobsStored     int                   `json:"jobs_stored"`
	ErrorCode      string                `json:"error_code,omitempty"`
}

// ListBySource returns the most-recent N crawl jobs for a source.
func (r *CrawlRepository) ListBySource(ctx context.Context, sourceID string, limit int) ([]CrawlJobSummary, error) {
	rows := []CrawlJobSummary{}
	err := r.db(ctx, true).Raw(`
        SELECT cj.id, cj.idempotency_key, cj.scheduled_at, cj.started_at, cj.finished_at,
               cj.status, cj.jobs_found, cj.jobs_stored, cj.error_code
          FROM crawl_jobs cj
         WHERE cj.source_id = ?
         ORDER BY cj.scheduled_at DESC
         LIMIT ?
    `, sourceID, limit).Scan(&rows).Error
	return rows, err
}

// LastCrawlAt returns the scheduled_at of the most recent crawl_jobs
// row, or the zero time when the ledger is empty. Used by the crawl
// watchdog to detect "nothing has crawled in N hours".
func (r *CrawlRepository) LastCrawlAt(ctx context.Context) (time.Time, error) {
	var row struct {
		Last *time.Time
	}
	err := r.db(ctx, true).Raw(`SELECT max(scheduled_at) AS last FROM crawl_jobs`).Scan(&row).Error
	if err != nil || row.Last == nil {
		return time.Time{}, err
	}
	return *row.Last, nil
}

// LastCountedFailure returns the most recent failed crawl job of a source
// whose error code is not in ignore (codes the failure breaker does not
// count, such as a rate-limited slice), or nil when there is none. Slices of
// one run share their scheduled tick, so jobs are ordered by when they were
// written.
func (r *CrawlRepository) LastCountedFailure(ctx context.Context, sourceID string, ignore []string) (*domain.CrawlJob, error) {
	q := r.db(ctx, true).Where("source_id = ? AND status = ?", sourceID, domain.CrawlFailed)
	if len(ignore) > 0 {
		q = q.Where("COALESCE(error_code, '') NOT IN ?", ignore)
	}
	var jobs []domain.CrawlJob
	if err := q.Order("created_at DESC, id DESC").Limit(1).Find(&jobs).Error; err != nil {
		return nil, fmt.Errorf("last counted failure of %s: %w", sourceID, err)
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	return &jobs[0], nil
}

// HasCrawlHistory reports whether a source has ever opened a crawl run or a
// crawl job (within retention).
func (r *CrawlRepository) HasCrawlHistory(ctx context.Context, sourceID string) (bool, error) {
	var jobs int64
	if err := r.db(ctx, true).Model(&domain.CrawlJob{}).Where("source_id = ?", sourceID).Limit(1).Count(&jobs).Error; err != nil {
		return false, fmt.Errorf("crawl jobs of %s: %w", sourceID, err)
	}
	if jobs > 0 {
		return true, nil
	}
	var runs int64
	if err := r.db(ctx, true).Unscoped().Model(&domain.CrawlRun{}).Where("source_id = ?", sourceID).Limit(1).Count(&runs).Error; err != nil {
		return false, fmt.Errorf("crawl runs of %s: %w", sourceID, err)
	}
	return runs > 0, nil
}
