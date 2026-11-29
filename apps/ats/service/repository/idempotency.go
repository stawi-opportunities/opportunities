package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// Idempotency rows are keyed by an explicit scope (rec.TenantID: the
// caller's tenant, or "profile:<id>" for a candidate who has no employer
// tenant), so the table is read and written under the system scope: the
// scope column, not RLS, separates callers.
type idempotencyRepository struct {
	datastore.BaseRepository[*models.IdempotencyRecord]
}

// NewIdempotencyRepository constructs an IdempotencyRepository.
func NewIdempotencyRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) IdempotencyRepository {
	return &idempotencyRepository{
		BaseRepository: datastore.NewBaseRepository[*models.IdempotencyRecord](
			ctx, dbPool, workMan, func() *models.IdempotencyRecord { return &models.IdempotencyRecord{} },
		),
	}
}

func (r *idempotencyRepository) db(ctx context.Context, readOnly bool) *gorm.DB {
	return r.Pool().DB(SystemScope(ctx, "idempotency keys"), readOnly)
}

func (r *idempotencyRepository) Get(ctx context.Context, scope, key, route string) (*models.IdempotencyRecord, error) {
	var rec models.IdempotencyRecord
	err := r.db(ctx, false).Where("tenant_id = ? AND key = ? AND route = ?", scope, key, route).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get idempotency: %w", err)
	}
	return &rec, nil
}

// staleClaim is how long an in-progress claim blocks its key: a claim
// older than this belongs to a request that died, and is taken over. It is
// far above any handler's run time (their peers have client timeouts well
// under a minute), so a slow request is never run twice; a request whose
// response could not be stored blocks its key this long, not forever.
const staleClaim = 30 * time.Minute

func (r *idempotencyRepository) Claim(ctx context.Context, rec *models.IdempotencyRecord) (*models.IdempotencyRecord, error) {
	if rec == nil || rec.TenantID == "" {
		return nil, errors.New("ats: idempotency record needs its scope")
	}
	// Drop an abandoned claim of this key first (never a completed one).
	if err := r.db(ctx, false).Unscoped().
		Where("tenant_id = ? AND key = ? AND route = ? AND status_code = 0 AND created_at < ?",
			rec.TenantID, rec.Key, rec.Route, time.Now().UTC().Add(-staleClaim)).
		Delete(&models.IdempotencyRecord{}).Error; err != nil {
		return nil, fmt.Errorf("ats: expire idempotency claim: %w", err)
	}
	err := r.db(ctx, false).Create(rec).Error
	if err == nil {
		return nil, nil
	}
	if !data.ErrorIsDuplicateKey(err) {
		return nil, fmt.Errorf("ats: claim idempotency key: %w", err)
	}
	existing, gErr := r.Get(ctx, rec.TenantID, rec.Key, rec.Route)
	if gErr != nil {
		return nil, gErr
	}
	if existing == nil {
		// Released between the insert and the read: report in progress.
		return &models.IdempotencyRecord{Key: rec.Key, Route: rec.Route, RequestHash: rec.RequestHash}, nil
	}
	return existing, nil
}

func (r *idempotencyRepository) Complete(ctx context.Context, rec *models.IdempotencyRecord) error {
	res := r.db(ctx, false).Table(models.IdempotencyRecord{}.TableName()).Where("id = ?", rec.ID).
		Updates(map[string]any{"response": rec.Response, "status_code": rec.StatusCode})
	if res.Error != nil {
		return fmt.Errorf("ats: complete idempotency key: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("ats: complete idempotency key %s: %d rows updated", rec.ID, res.RowsAffected)
	}
	return nil
}

func (r *idempotencyRepository) Release(ctx context.Context, rec *models.IdempotencyRecord) error {
	if err := r.db(ctx, false).Unscoped().Where("id = ?", rec.ID).Delete(&models.IdempotencyRecord{}).Error; err != nil {
		return fmt.Errorf("ats: release idempotency key: %w", err)
	}
	return nil
}
