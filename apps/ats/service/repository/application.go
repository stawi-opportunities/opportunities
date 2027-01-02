package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

type applicationRepository struct {
	datastore.BaseRepository[*models.Application]
}

// NewApplicationRepository constructs an ApplicationRepository.
func NewApplicationRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) ApplicationRepository {
	return &applicationRepository{
		BaseRepository: datastore.NewBaseRepository[*models.Application](
			ctx, dbPool, workMan, func() *models.Application { return &models.Application{} },
		),
	}
}

func (r *applicationRepository) GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Application, error) {
	var a models.Application
	err := r.Pool().DB(ctx, true).
		Where("id = ? AND tenant_id = ? AND partition_id = ?", id, tenantID, partitionID).
		First(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get application: %w", err)
	}
	return &a, nil
}

func (r *applicationRepository) GetActive(ctx context.Context, tenantID, partitionID, jobID, profileID string) (*models.Application, error) {
	return getActive(r.Pool().DB(ctx, true), tenantID, partitionID, jobID, profileID)
}

func (r *applicationRepository) GetActiveForCandidate(ctx context.Context, tenantID, partitionID, jobID, profileID string) (*models.Application, error) {
	return getActive(r.Pool().DB(SystemScope(ctx, "candidate apply: replay"), true), tenantID, partitionID, jobID, profileID)
}

func getActive(db *gorm.DB, tenantID, partitionID, jobID, profileID string) (*models.Application, error) {
	var a models.Application
	err := db.Where("tenant_id = ? AND partition_id = ? AND job_id = ? AND profile_id = ? AND status = ?",
		tenantID, partitionID, jobID, profileID, models.AppStatusActive).
		First(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get active application: %w", err)
	}
	return &a, nil
}

func (r *applicationRepository) ListByJob(ctx context.Context, tenantID, partitionID, jobID, stage string, page Page) ([]*models.Application, error) {
	q := r.Pool().DB(ctx, true).
		Where("tenant_id = ? AND partition_id = ? AND job_id = ?", tenantID, partitionID, jobID)
	if stage != "" {
		q = q.Where("stage = ?", stage)
	}
	var out []*models.Application
	if err := keyset(q, page).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: list applications: %w", err)
	}
	return out, nil
}

func (r *applicationRepository) ListByProfileAllTenants(ctx context.Context, profileID string, page Page) ([]*models.Application, error) {
	q := r.Pool().DB(SystemScope(ctx, "candidate: own applications"), true).
		Where("profile_id = ? AND consent_at IS NOT NULL", profileID)
	var out []*models.Application
	if err := keyset(q, page).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("ats: list applications for profile: %w", err)
	}
	return out, nil
}

func (r *applicationRepository) GetForCandidate(ctx context.Context, id, profileID string) (*models.Application, error) {
	var a models.Application
	err := r.Pool().DB(SystemScope(ctx, "candidate: own application"), true).
		Where("id = ? AND profile_id = ? AND consent_at IS NOT NULL", id, profileID).First(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get own application: %w", err)
	}
	return &a, nil
}

func (r *applicationRepository) CountByProfileSince(ctx context.Context, profileID string, since time.Time) (int64, error) {
	var n int64
	err := r.Pool().DB(SystemScope(ctx, "candidate apply: rate limit"), true).Model(&models.Application{}).
		Where("profile_id = ? AND source = ? AND created_at >= ?", profileID, models.SourceApplyForm, since).
		Count(&n).Error
	if err != nil {
		return 0, fmt.Errorf("ats: count recent applications: %w", err)
	}
	return n, nil
}

func (r *applicationRepository) CountByStatus(ctx context.Context, tenantID, partitionID, status string) (int64, error) {
	q := r.Pool().DB(ctx, true).Model(&models.Application{}).
		Where("tenant_id = ? AND partition_id = ?", tenantID, partitionID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return 0, fmt.Errorf("ats: count applications: %w", err)
	}
	return n, nil
}

func (r *applicationRepository) CreateWithEvent(ctx context.Context, a *models.Application, ev *models.StageEvent) error {
	return createWithEvent(r.Pool().DB(ctx, false), a, ev)
}

func (r *applicationRepository) CreateForCandidate(ctx context.Context, a *models.Application, ev *models.StageEvent) error {
	if a.TenantID == "" || a.PartitionID == "" {
		return fmt.Errorf("%w: the job's partition is required", models.ErrInvalid)
	}
	return createWithEvent(r.Pool().DB(SystemScope(ctx, "candidate apply: write to employer partition"), false), a, ev)
}

func createWithEvent(db *gorm.DB, a *models.Application, ev *models.StageEvent) error {
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(a).Error; err != nil {
			return err
		}
		if ev == nil {
			return nil
		}
		ev.ApplicationID = a.ID
		ev.TenantID, ev.PartitionID = a.TenantID, a.PartitionID
		return tx.Create(ev).Error
	})
	if data.ErrorIsDuplicateKey(err) {
		return fmt.Errorf("%w: active application already exists", models.ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("ats: create application: %w", err)
	}
	return nil
}

func (r *applicationRepository) Transition(ctx context.Context, a *models.Application, fields []string,
	ev *models.StageEvent, hire *models.HireOutcome,
) error {
	occurredAt := time.Now().UTC()
	return r.Pool().DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		a.StageRevision++
		fields = withField(fields, "stage_revision")
		if err := updateVersioned(tx, a, fields); err != nil {
			return err
		}
		if ev != nil {
			ev.ApplicationID = a.ID
			ev.TenantID, ev.PartitionID = a.TenantID, a.PartitionID
			if err := tx.Create(ev).Error; err != nil {
				return fmt.Errorf("ats: record stage event: %w", err)
			}
		}
		if hire != nil {
			hire.TenantID, hire.PartitionID = a.TenantID, a.PartitionID
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(hire).Error; err != nil {
				return fmt.Errorf("ats: record hire outcome: %w", err)
			}
		}
		// Only a seeker who applied or consented to discovery receives the
		// stage stream; a profile an employer typed in stays private. The
		// row is written in this transaction so it commits with the change.
		if a.ConsentAt != nil && ev != nil {
			msg, err := models.NewApplicationStageOutbox(a, ev, occurredAt)
			if err != nil {
				return err
			}
			if err := tx.Create(msg).Error; err != nil {
				return fmt.Errorf("ats: record stage outbox: %w", err)
			}
		}
		return nil
	})
}

// withField returns fields with field appended once.
func withField(fields []string, field string) []string {
	for _, f := range fields {
		if f == field {
			return fields
		}
	}
	return append(fields, field)
}

func (r *applicationRepository) RecordCandidateApply(ctx context.Context, a *models.Application) error {
	return updateVersioned(r.Pool().DB(SystemScope(ctx, "candidate apply: consent on an existing application"), false),
		a, []string{"source", "consent_at", "consent_text", "cover_note"})
}

type stageEventRepository struct {
	datastore.BaseRepository[*models.StageEvent]
}

// NewStageEventRepository constructs a StageEventRepository.
func NewStageEventRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) StageEventRepository {
	return &stageEventRepository{
		BaseRepository: datastore.NewBaseRepository[*models.StageEvent](
			ctx, dbPool, workMan, func() *models.StageEvent { return &models.StageEvent{} },
		),
	}
}

// CandidateErasure counts what EraseCandidate changed.
type CandidateErasure struct {
	Applications       int64
	InterviewsCanceled int64
}

// eraseNote is the stage history entry an employer reads.
const eraseNote = "Applicant deleted their account"

// EraseCandidate withdraws and anonymises every application of profileID in
// every employer partition (including soft-deleted rows): an active one is
// withdrawn, the candidate's note, the consent text, the employer's summary
// and score and any source reference are cleared, the profile id becomes
// models.DeletedApplicantPrefix plus the application id, stage events the
// candidate made and hire outcomes are moved to that placeholder, and open
// interviews are canceled. A second call finds nothing (idempotent).
func (r *applicationRepository) EraseCandidate(ctx context.Context, profileID string, now time.Time) (CandidateErasure, error) {
	var out CandidateErasure
	if profileID == "" || strings.HasPrefix(profileID, models.DeletedApplicantPrefix) {
		return out, fmt.Errorf("%w: profile id required", models.ErrInvalid)
	}
	db := r.Pool().DB(SystemScope(ctx, "candidate: delete account"), false)
	err := db.Transaction(func(tx *gorm.DB) error {
		var apps []*models.Application
		if err := tx.Unscoped().Where("profile_id = ?", profileID).Find(&apps).Error; err != nil {
			return fmt.Errorf("ats: find applications to erase: %w", err)
		}
		for _, a := range apps {
			placeholder := models.DeletedApplicantPrefix + a.ID
			updates := map[string]any{
				"profile_id": placeholder, "candidate_id": "", "cover_note": "", "consent_text": "", "consent_at": nil, "access_id": "",
				"summary": "", "score": 0, "source_ref": "", "applicant_deleted_at": now,
				"modified_at": now, "version": gorm.Expr("version + 1"),
			}
			if a.Status == models.AppStatusActive {
				updates["status"], updates["stage"] = models.AppStatusWithdrawn, models.StageWithdrawn
			}
			// On the version read: an employer's concurrent advance or hire
			// makes this fail with ErrConflict (the caller retries) instead of
			// being overwritten with a stale status.
			res := tx.Table(models.Application{}.TableName()).Where("id = ? AND version = ?", a.ID, a.Version).Updates(updates)
			if res.Error != nil {
				return fmt.Errorf("ats: anonymise application: %w", res.Error)
			}
			if res.RowsAffected == 0 {
				return fmt.Errorf("%w: application changed while it was being anonymised", models.ErrConflict)
			}
			// Notes written about the person on the stage history go too.
			if err := tx.Table(models.StageEvent{}.TableName()).Where("application_id = ?", a.ID).
				Updates(map[string]any{"note": "", "modified_at": now}).Error; err != nil {
				return fmt.Errorf("ats: clear stage notes: %w", err)
			}
			ev := &models.StageEvent{
				ApplicationID: a.ID, FromStage: a.Stage, ToStage: models.StageWithdrawn,
				ActorProfileID: placeholder, Note: eraseNote,
			}
			if a.Status != models.AppStatusActive {
				ev.ToStage = a.Stage
			}
			ev.TenantID, ev.PartitionID = a.TenantID, a.PartitionID
			if err := tx.Create(ev).Error; err != nil {
				return fmt.Errorf("ats: record account deletion: %w", err)
			}
			// The candidate's own events (and this one: GenID stamps the
			// caller's access id) carry no trace of their account.
			if err := tx.Table(models.StageEvent{}.TableName()).
				Where("application_id = ? AND (actor_profile_id = ? OR id = ?)", a.ID, profileID, ev.ID).
				Updates(map[string]any{"actor_profile_id": placeholder, "access_id": ""}).Error; err != nil {
				return fmt.Errorf("ats: anonymise stage events: %w", err)
			}
			if err := tx.Table(models.HireOutcome{}.TableName()).
				Where("application_id = ? AND profile_id = ?", a.ID, profileID).
				Updates(map[string]any{"profile_id": placeholder, "modified_at": now}).Error; err != nil {
				return fmt.Errorf("ats: anonymise hire outcome: %w", err)
			}
			// Stored replies (idempotency) and queued or sent messages carry
			// the application with the candidate's note and profile id.
			like := "%" + a.ID + "%"
			if err := tx.Unscoped().Where("response LIKE ?", like).Delete(&models.IdempotencyRecord{}).Error; err != nil {
				return fmt.Errorf("ats: drop stored replies: %w", err)
			}
			if err := tx.Unscoped().Where("payload_json LIKE ? AND status <> ?", like, models.OutboxSending).
				Delete(&models.OutboxMessage{}).Error; err != nil {
				return fmt.Errorf("ats: drop messages: %w", err)
			}
			if err := tx.Unscoped().Where("payload_json LIKE ? AND status <> ?", like, models.OutboxSending).
				Delete(&models.ApplicationStageOutbox{}).Error; err != nil {
				return fmt.Errorf("ats: drop stage outbox events: %w", err)
			}
			res = tx.Table(models.Interview{}.TableName()).
				Where("application_id = ? AND status IN ? AND deleted_at IS NULL", a.ID,
					[]string{models.InterviewProposed, models.InterviewScheduled}).
				Updates(map[string]any{"status": models.InterviewCanceled, "modified_at": now})
			if res.Error != nil {
				return fmt.Errorf("ats: cancel interviews: %w", res.Error)
			}
			out.InterviewsCanceled += res.RowsAffected
			out.Applications++
		}
		return nil
	})
	if err != nil {
		return CandidateErasure{}, err
	}
	return out, nil
}
