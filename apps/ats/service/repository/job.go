package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

type jobRepository struct {
	datastore.BaseRepository[*models.Job]
}

// NewJobRepository constructs a JobRepository on the given pool.
func NewJobRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) JobRepository {
	return &jobRepository{
		BaseRepository: datastore.NewBaseRepository[*models.Job](
			ctx, dbPool, workMan, func() *models.Job { return &models.Job{} },
		),
	}
}

func (r *jobRepository) GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Job, error) {
	var j models.Job
	err := r.Pool().DB(ctx, true).
		Where("id = ? AND tenant_id = ? AND partition_id = ?", id, tenantID, partitionID).
		First(&j).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get job: %w", err)
	}
	return &j, nil
}

func (r *jobRepository) GetListed(ctx context.Context, id string) (*models.Job, error) {
	var j models.Job
	err := r.Pool().DB(SystemScope(ctx, "candidate apply: public job lookup"), true).
		Where("id = ? AND status = ? AND visibility = ?", id, models.JobStatusOpen, models.VisibilityPublished).
		First(&j).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get listed job: %w", err)
	}
	return &j, nil
}

func (r *jobRepository) GetAnyPartition(ctx context.Context, ids []string) (map[string]*models.Job, error) {
	out := make(map[string]*models.Job, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []*models.Job
	if err := r.Pool().DB(SystemScope(ctx, "candidate applications: job titles"), true).
		Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("ats: get jobs: %w", err)
	}
	for _, j := range rows {
		out[j.ID] = j
	}
	return out, nil
}

func (r *jobRepository) ListByPartition(ctx context.Context, tenantID, partitionID, status string, page Page) ([]*models.Job, error) {
	q := r.Pool().DB(ctx, true).
		Where("tenant_id = ? AND partition_id = ?", tenantID, partitionID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var out []*models.Job
	if err := keyset(q, page).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: list jobs: %w", err)
	}
	return out, nil
}

func (r *jobRepository) CountByStatus(ctx context.Context, tenantID, partitionID, status string) (int64, error) {
	q := r.Pool().DB(ctx, true).Model(&models.Job{}).
		Where("tenant_id = ? AND partition_id = ?", tenantID, partitionID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return 0, fmt.Errorf("ats: count jobs: %w", err)
	}
	return n, nil
}

func (r *jobRepository) SaveListing(ctx context.Context, job *models.Job, fields []string, msg *models.OutboxMessage) error {
	return r.Pool().DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := updateVersioned(tx, job, fields); err != nil {
			return err
		}
		if msg == nil {
			return nil
		}
		msg.TenantID, msg.PartitionID = job.TenantID, job.PartitionID
		if err := tx.Create(msg).Error; err != nil {
			return fmt.Errorf("ats: record listing change: %w", err)
		}
		return nil
	})
}

// ListListed returns every open, published job in the partition, oldest id
// first so a batch refresh is deterministic.
func (r *jobRepository) ListListed(ctx context.Context, tenantID, partitionID string) ([]*models.Job, error) {
	var out []*models.Job
	if err := r.Pool().DB(ctx, true).
		Where("tenant_id = ? AND partition_id = ? AND status = ? AND visibility = ?",
			tenantID, partitionID, models.JobStatusOpen, models.VisibilityPublished).
		Order("id").Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: list listed jobs: %w", err)
	}
	return out, nil
}

// UpdateEmployerName rewrites the display employer on every job in the
// partition after a company profile rename.
func (r *jobRepository) UpdateEmployerName(ctx context.Context, tenantID, partitionID, name string) error {
	if err := r.Pool().DB(ctx, false).Exec(
		`UPDATE ats_jobs SET employer_name = ?, modified_at = NOW() WHERE tenant_id = ? AND partition_id = ? AND deleted_at IS NULL`,
		name, tenantID, partitionID).Error; err != nil {
		return fmt.Errorf("ats: update employer name: %w", err)
	}
	return nil
}

// keyset orders q newest first and applies page.
func keyset(q *gorm.DB, page Page) *gorm.DB {
	limit := page.Limit
	if limit <= 0 || limit > 501 {
		limit = 50
	}
	if page.AfterID != "" {
		q = q.Where("id < ?", page.AfterID)
	}
	return q.Order("id DESC").Limit(limit)
}

// updateVersioned writes fields of m when the row is still at the version m
// was read at (BeforeUpdate bumps the version). Zero rows means another
// writer got there first: ErrConflict, and nothing is written.
func updateVersioned(tx *gorm.DB, m interface {
	GetID() string
	GetVersion() uint
}, fields []string,
) error {
	cols := append([]string{"version", "modified_at", "modified_by"}, fields...)
	res := tx.Model(m).Where("id = ? AND version = ?", m.GetID(), m.GetVersion()).Select(cols).Updates(m)
	if res.Error != nil {
		return fmt.Errorf("ats: update: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: changed by another request; reload and retry", models.ErrConflict)
	}
	return nil
}
