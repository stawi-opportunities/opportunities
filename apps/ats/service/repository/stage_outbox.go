package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

const stageOutboxMaxAttempts = 8

type applicationStageOutboxRepository struct {
	datastore.BaseRepository[*models.ApplicationStageOutbox]
}

// NewApplicationStageOutboxRepository constructs the stage outbox repository.
func NewApplicationStageOutboxRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) ApplicationStageOutboxRepository {
	return &applicationStageOutboxRepository{
		BaseRepository: datastore.NewBaseRepository[*models.ApplicationStageOutbox](
			ctx, dbPool, workMan, func() *models.ApplicationStageOutbox { return &models.ApplicationStageOutbox{} },
		),
	}
}

// Claim leases due rows using conditional updates. The candidate select is
// only a hint: the UPDATE re-checks status, attempts and lease expiry, so two
// replicas racing on the same row cannot both win it. No locking clause is
// used; correctness comes from the conditional write.
func (r *applicationStageOutboxRepository) Claim(ctx context.Context, limit int, lease time.Duration) ([]*models.ApplicationStageOutbox, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	now := time.Now().UTC()
	table := models.ApplicationStageOutbox{}.TableName()
	db := r.Pool().DB(ctx, false)

	// Rows whose lease expired after the last attempt stay failed, not retried.
	if err := db.Table(table).
		Where("deleted_at IS NULL AND status = ? AND lease_until IS NOT NULL AND lease_until < ? AND attempts >= ?",
			models.OutboxSending, now, stageOutboxMaxAttempts).
		Updates(map[string]any{
			"status":      models.OutboxFailed,
			"claim_token": "",
			"lease_until": nil,
			"modified_at": now,
			"version":     gorm.Expr("version + 1"),
		}).Error; err != nil {
		return nil, fmt.Errorf("ats: fail exhausted stage outbox leases: %w", err)
	}

	var candidates []struct{ ID string }
	if err := db.Table(table).
		Select("id").
		Where("deleted_at IS NULL AND attempts < ?", stageOutboxMaxAttempts).
		Where("((status = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)) OR (status = ? AND lease_until IS NOT NULL AND lease_until < ?))",
			models.OutboxPending, now, models.OutboxSending, now).
		Order("created_at ASC, id ASC").
		Limit(limit).
		Scan(&candidates).Error; err != nil {
		return nil, fmt.Errorf("ats: list due stage outbox rows: %w", err)
	}

	out := make([]*models.ApplicationStageOutbox, 0, len(candidates))
	for _, candidate := range candidates {
		token := util.IDString()
		res := db.Table(table).
			Where("id = ? AND deleted_at IS NULL AND attempts < ?", candidate.ID, stageOutboxMaxAttempts).
			Where("((status = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)) OR (status = ? AND lease_until IS NOT NULL AND lease_until < ?))",
				models.OutboxPending, now, models.OutboxSending, now).
			Updates(map[string]any{
				"status":      models.OutboxSending,
				"claim_token": token,
				"lease_until": now.Add(lease),
				"attempts":    gorm.Expr("attempts + 1"),
				"modified_at": now,
				"version":     gorm.Expr("version + 1"),
			})
		if res.Error != nil {
			return nil, fmt.Errorf("ats: claim stage outbox row %s: %w", candidate.ID, res.Error)
		}
		if res.RowsAffected == 0 {
			continue
		}
		var row models.ApplicationStageOutbox
		if err := db.Where("id = ?", candidate.ID).Take(&row).Error; err != nil {
			return nil, fmt.Errorf("ats: read claimed stage outbox row %s: %w", candidate.ID, err)
		}
		out = append(out, &row)
	}
	return out, nil
}

func (r *applicationStageOutboxRepository) Renew(ctx context.Context, id, claimToken string, lease time.Duration) error {
	now := time.Now().UTC()
	res := r.Pool().DB(ctx, false).Table(models.ApplicationStageOutbox{}.TableName()).
		Where("id = ? AND deleted_at IS NULL AND status = ? AND claim_token = ? AND claim_token <> ''",
			id, models.OutboxSending, claimToken).
		Updates(map[string]any{
			"lease_until": now.Add(lease),
			"modified_at": now,
			"version":     gorm.Expr("version + 1"),
		})
	return stageOutboxHeld(res, id)
}

func (r *applicationStageOutboxRepository) MarkSent(ctx context.Context, id, claimToken string) error {
	now := time.Now().UTC()
	res := r.Pool().DB(ctx, false).Table(models.ApplicationStageOutbox{}.TableName()).
		Where("id = ? AND deleted_at IS NULL AND status = ? AND claim_token = ? AND claim_token <> ''",
			id, models.OutboxSending, claimToken).
		Updates(map[string]any{
			"status":          models.OutboxSent,
			"claim_token":     "",
			"lease_until":     nil,
			"next_attempt_at": nil,
			"modified_at":     now,
			"version":         gorm.Expr("version + 1"),
		})
	return stageOutboxHeld(res, id)
}

func (r *applicationStageOutboxRepository) MarkFailed(ctx context.Context, id, claimToken string, retryAfter time.Duration) error {
	now := time.Now().UTC()
	if retryAfter < 0 {
		retryAfter = 0
	}
	res := r.Pool().DB(ctx, false).Table(models.ApplicationStageOutbox{}.TableName()).
		Where("id = ? AND deleted_at IS NULL AND status = ? AND claim_token = ? AND claim_token <> ''",
			id, models.OutboxSending, claimToken).
		Updates(map[string]any{
			"status": gorm.Expr("CASE WHEN attempts >= ? THEN ? ELSE ? END",
				stageOutboxMaxAttempts, models.OutboxFailed, models.OutboxPending),
			"next_attempt_at": now.Add(retryAfter),
			"claim_token":     "",
			"lease_until":     nil,
			"modified_at":     now,
			"version":         gorm.Expr("version + 1"),
		})
	return stageOutboxHeld(res, id)
}

func stageOutboxHeld(res *gorm.DB, id string) error {
	if res.Error != nil {
		return fmt.Errorf("ats: update stage outbox row %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: stage outbox row %s is not held by this sender", models.ErrNotFound, id)
	}
	return nil
}
