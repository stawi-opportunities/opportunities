package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
)

// VerificationRepository stores employer verification state in the workspace
// registry partition. Every write is a conditional update or an idempotent
// insert: no database locks are taken.
type VerificationRepository interface {
	// Get returns the workspace's verification row, or nil when it has never
	// been evaluated/revoked.
	Get(ctx context.Context, workspaceID string) (*models.EmployerVerification, error)
	// SaveEvaluation stores the deterministic evaluation outcome. A revoked
	// workspace stays revoked (the existing row is returned). Concurrent
	// evaluations converge: a stale version returns models.ErrConflict for
	// the caller to retry.
	SaveEvaluation(ctx context.Context, v *models.EmployerVerification) (*models.EmployerVerification, error)
	// Revoke records a moderator revocation with actor and reason, and writes
	// the admin audit entry in the same transaction. It is idempotent: a
	// workspace already revoked returns its row with changed=false and no
	// second audit row.
	Revoke(ctx context.Context, workspaceID, actor, reason string, now time.Time) (v *models.EmployerVerification, changed bool, err error)
}

type verificationRepository struct {
	pool     pool.Pool
	registry Registry
}

// NewVerificationRepository constructs a VerificationRepository over the
// workspace registry partition.
func NewVerificationRepository(dbPool pool.Pool, registry Registry) VerificationRepository {
	return &verificationRepository{pool: dbPool, registry: registry}
}

func (r *verificationRepository) db(ctx context.Context, readOnly bool) *gorm.DB {
	// The registry is bound from configuration, not from the request, exactly
	// as WorkspaceRepository does.
	return r.pool.DB(withRegistryClaims(ctx, r.registry), readOnly)
}

func (r *verificationRepository) stamp(m *data.BaseModel) {
	if m.TenantID == "" {
		m.TenantID = r.registry.TenantID
	}
	if m.PartitionID == "" {
		m.PartitionID = r.registry.PartitionID
	}
}

func (r *verificationRepository) Get(ctx context.Context, workspaceID string) (*models.EmployerVerification, error) {
	v, err := first[models.EmployerVerification](r.db(ctx, true).Where("workspace_id = ?", workspaceID))
	if err != nil {
		return nil, fmt.Errorf("ats: get employer verification: %w", err)
	}
	return v, nil
}

func (r *verificationRepository) SaveEvaluation(ctx context.Context, v *models.EmployerVerification) (*models.EmployerVerification, error) {
	if v == nil || v.WorkspaceID == "" {
		return nil, fmt.Errorf("%w: verification workspace_id required", models.ErrInvalid)
	}
	existing, err := r.Get(ctx, v.WorkspaceID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if existing != nil {
		if existing.Status == models.EmployerVerificationRevoked {
			return existing, nil
		}
		res := r.db(ctx, false).Table(models.EmployerVerification{}.TableName()).
			Where("id = ? AND version = ? AND status <> ?", existing.ID, existing.Version, models.EmployerVerificationRevoked).
			Updates(map[string]any{
				"status": v.Status, "evidence_json": v.EvidenceJSON,
				"evaluated_at": v.EvaluatedAt, "verified_at": v.VerifiedAt,
				"modified_at": now, "version": existing.Version + 1,
			})
		if res.Error != nil {
			return nil, fmt.Errorf("ats: save employer verification: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return nil, fmt.Errorf("%w: employer verification changed; retry", models.ErrConflict)
		}
		updated := *existing
		updated.Status, updated.EvidenceJSON = v.Status, v.EvidenceJSON
		updated.EvaluatedAt, updated.VerifiedAt = v.EvaluatedAt, v.VerifiedAt
		updated.ModifiedAt, updated.Version = now, existing.Version+1
		return &updated, nil
	}
	r.stamp(&v.BaseModel)
	v.ID = ""
	if err := r.db(ctx, false).Create(v).Error; err != nil {
		if data.ErrorIsDuplicateKey(err) {
			return nil, fmt.Errorf("%w: employer verification already exists; retry", models.ErrConflict)
		}
		return nil, fmt.Errorf("ats: create employer verification: %w", err)
	}
	return v, nil
}

func (r *verificationRepository) Revoke(
	ctx context.Context, workspaceID, actor, reason string, now time.Time,
) (*models.EmployerVerification, bool, error) {
	if workspaceID == "" || actor == "" || reason == "" {
		return nil, false, fmt.Errorf("%w: workspace_id, actor and reason required", models.ErrInvalid)
	}
	var out *models.EmployerVerification
	changed := false
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		existing, err := first[models.EmployerVerification](tx.Where("workspace_id = ?", workspaceID))
		if err != nil {
			return fmt.Errorf("ats: read employer verification: %w", err)
		}
		before := map[string]any{"status": models.EmployerVerificationUnverified}
		if existing != nil {
			before = map[string]any{
				"status": existing.Status, "verified_at": existing.VerifiedAt,
				"revoked_at": existing.RevokedAt, "revoked_by": existing.RevokedBy,
				"revocation_reason": existing.RevocationReason,
			}
			if existing.Status == models.EmployerVerificationRevoked {
				out = existing
				return nil
			}
			res := tx.Table(models.EmployerVerification{}.TableName()).
				Where("id = ? AND version = ? AND status <> ?", existing.ID, existing.Version, models.EmployerVerificationRevoked).
				Updates(map[string]any{
					"status": models.EmployerVerificationRevoked, "revoked_at": now,
					"revoked_by": actor, "revocation_reason": reason,
					"modified_at": now, "version": existing.Version + 1,
				})
			if res.Error != nil {
				return fmt.Errorf("ats: revoke employer verification: %w", res.Error)
			}
			if res.RowsAffected == 0 {
				return fmt.Errorf("%w: employer verification changed; retry", models.ErrConflict)
			}
			updated := *existing
			updated.Status = models.EmployerVerificationRevoked
			updated.RevokedAt, updated.RevokedBy, updated.RevocationReason = &now, actor, reason
			updated.ModifiedAt, updated.Version = now, existing.Version+1
			existing = &updated
		}
		if existing == nil {
			existing = &models.EmployerVerification{
				WorkspaceID: workspaceID, Status: models.EmployerVerificationRevoked,
				EvidenceJSON: "{}", RevokedAt: &now, RevokedBy: actor, RevocationReason: reason,
			}
			r.stamp(&existing.BaseModel)
			if err := tx.Create(existing).Error; err != nil {
				if data.ErrorIsDuplicateKey(err) {
					return fmt.Errorf("%w: employer verification already exists; retry", models.ErrConflict)
				}
				return fmt.Errorf("ats: create revoked employer verification: %w", err)
			}
		}
		entry, err := adminaudit.NewEntry(adminaudit.Change{
			ActorID: actor, Action: "employer_verification.revoke",
			ResourceType: "employer_verification", ResourceID: workspaceID,
			Before: before,
			After: map[string]any{
				"status": existing.Status, "revoked_at": existing.RevokedAt,
				"revoked_by": existing.RevokedBy, "revocation_reason": existing.RevocationReason,
			},
			Reason: reason,
		})
		if err != nil {
			return fmt.Errorf("ats: build revocation audit entry: %w", err)
		}
		if err := adminaudit.RecordTx(tx, entry); err != nil {
			return fmt.Errorf("ats: record revocation audit: %w", err)
		}
		out = existing
		changed = true
		return nil
	})
	if err != nil {
		if errors.Is(err, models.ErrConflict) {
			return nil, false, err
		}
		return nil, false, err
	}
	return out, changed, nil
}
