package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
)

type availabilityRepository struct {
	datastore.BaseRepository[*models.Availability]
}

// NewAvailabilityRepository constructs an AvailabilityRepository.
func NewAvailabilityRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) AvailabilityRepository {
	return &availabilityRepository{
		BaseRepository: datastore.NewBaseRepository[*models.Availability](
			ctx, dbPool, workMan, func() *models.Availability { return &models.Availability{} },
		),
	}
}

func (r *availabilityRepository) GetByProfile(ctx context.Context, tenantID, partitionID, profileID string) (*models.Availability, error) {
	var a models.Availability
	err := r.Pool().DB(ctx, true).
		Where("tenant_id = ? AND partition_id = ? AND profile_id = ?", tenantID, partitionID, profileID).
		First(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get availability: %w", err)
	}
	return &a, nil
}

func (r *availabilityRepository) UpsertForProfile(ctx context.Context, a *models.Availability) error {
	existing, err := r.GetByProfile(ctx, a.TenantID, a.PartitionID, a.ProfileID)
	if err != nil {
		return err
	}
	if existing == nil {
		return r.Create(ctx, a)
	}
	existing.Timezone = a.Timezone
	existing.RulesJSON = a.RulesJSON
	existing.ExceptionsJSON = a.ExceptionsJSON
	_, err = r.Update(ctx, existing, "timezone", "rules_json", "exceptions_json", "modified_at", "modified_by")
	if err != nil {
		return fmt.Errorf("ats: update availability: %w", err)
	}
	*a = *existing
	return nil
}

func (r *availabilityRepository) ProfilesWithAvailability(ctx context.Context, tenantID, partitionID string, profileIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(profileIDs))
	if len(profileIDs) == 0 {
		return out, nil
	}
	var found []string
	if err := r.Pool().DB(ctx, true).Model(&models.Availability{}).
		Where("tenant_id = ? AND partition_id = ? AND profile_id IN ?", tenantID, partitionID, profileIDs).
		Pluck("profile_id", &found).Error; err != nil {
		return nil, fmt.Errorf("ats: panel availability: %w", err)
	}
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}

type interviewRepository struct {
	datastore.BaseRepository[*models.Interview]
}

// NewInterviewRepository constructs an InterviewRepository.
func NewInterviewRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) InterviewRepository {
	return &interviewRepository{
		BaseRepository: datastore.NewBaseRepository[*models.Interview](
			ctx, dbPool, workMan, func() *models.Interview { return &models.Interview{} },
		),
	}
}

func (r *interviewRepository) GetInPartition(ctx context.Context, tenantID, partitionID, id string) (*models.Interview, error) {
	var iv models.Interview
	err := r.Pool().DB(ctx, true).
		Where("id = ? AND tenant_id = ? AND partition_id = ?", id, tenantID, partitionID).
		First(&iv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get interview: %w", err)
	}
	return &iv, nil
}

func (r *interviewRepository) CancelProposed(ctx context.Context, tenantID, partitionID, applicationID, jobID string) (int64, error) {
	db := r.Pool().DB(ctx, false)
	q := db.Table(models.Interview{}.TableName()).
		Where("tenant_id = ? AND partition_id = ? AND status = ? AND deleted_at IS NULL", tenantID, partitionID, models.InterviewProposed)
	switch {
	case applicationID != "":
		q = q.Where("application_id = ?", applicationID)
	case jobID != "":
		q = q.Where("application_id IN (?)", db.Table(models.Application{}.TableName()).Select("id").
			Where("tenant_id = ? AND partition_id = ? AND job_id = ?", tenantID, partitionID, jobID))
	default:
		return 0, fmt.Errorf("%w: application or job required", models.ErrInvalid)
	}
	res := q.Updates(map[string]any{"status": models.InterviewCanceled, "modified_at": time.Now().UTC()})
	if res.Error != nil {
		return 0, fmt.Errorf("ats: cancel proposed interviews: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *interviewRepository) ListByApplication(ctx context.Context, tenantID, partitionID, applicationID string, limit int) ([]*models.Interview, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var out []*models.Interview
	err := r.Pool().DB(ctx, true).
		Where("tenant_id = ? AND partition_id = ? AND application_id = ?", tenantID, partitionID, applicationID).
		Order("created_at DESC").Limit(limit).
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("ats: list interviews: %w", err)
	}
	return out, nil
}

func (r *interviewRepository) ListUpcoming(ctx context.Context, tenantID, partitionID string, from, to time.Time, limit int) ([]*models.Interview, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []*models.Interview
	err := r.Pool().DB(ctx, true).
		Where("tenant_id = ? AND partition_id = ? AND status = ? AND slot_start IS NOT NULL AND slot_start >= ? AND slot_start < ?",
			tenantID, partitionID, models.InterviewScheduled, from, to).
		Order("slot_start ASC").
		Limit(limit).
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("ats: list upcoming interviews: %w", err)
	}
	return out, nil
}

func (r *interviewRepository) ListScheduledBusy(ctx context.Context, tenantID, partitionID string, from, to time.Time) ([]*models.Interview, error) {
	var out []*models.Interview
	err := r.Pool().DB(ctx, true).
		Where("tenant_id = ? AND partition_id = ? AND status = ? AND slot_start IS NOT NULL AND slot_end IS NOT NULL AND slot_start < ? AND slot_end > ?",
			tenantID, partitionID, models.InterviewScheduled, to, from).
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("ats: list busy: %w", err)
	}
	return out, nil
}

func (r *interviewRepository) CountInRange(ctx context.Context, tenantID, partitionID string, from, to time.Time) (int64, error) {
	var n int64
	err := r.Pool().DB(ctx, true).Model(&models.Interview{}).
		Where("tenant_id = ? AND partition_id = ? AND status = ? AND slot_start >= ? AND slot_start < ?",
			tenantID, partitionID, models.InterviewScheduled, from, to).
		Count(&n).Error
	if err != nil {
		return 0, fmt.Errorf("ats: count interviews: %w", err)
	}
	return n, nil
}

type hireOutcomeRepository struct {
	datastore.BaseRepository[*models.HireOutcome]
}

// NewHireOutcomeRepository constructs a HireOutcomeRepository.
func NewHireOutcomeRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) HireOutcomeRepository {
	return &hireOutcomeRepository{
		BaseRepository: datastore.NewBaseRepository[*models.HireOutcome](
			ctx, dbPool, workMan, func() *models.HireOutcome { return &models.HireOutcome{} },
		),
	}
}

func (r *hireOutcomeRepository) GetByApplication(ctx context.Context, applicationID string) (*models.HireOutcome, error) {
	var h models.HireOutcome
	err := r.Pool().DB(ctx, true).Where("application_id = ?", applicationID).First(&h).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get hire outcome: %w", err)
	}
	return &h, nil
}

func (r *hireOutcomeRepository) ListHiresForPartitions(ctx context.Context, partitions []string) ([]HiredCandidateRow, error) {
	if len(partitions) == 0 {
		return []HiredCandidateRow{}, nil
	}
	var rows []HiredCandidateRow
	err := r.Pool().DB(SystemScope(ctx, "tradeflow hire import"), true).
		Table(models.HireOutcome{}.TableName()+" AS h").
		Select("h.id AS hire_id, h.partition_id AS partition_id, "+
			"h.application_id AS application_id, h.job_id AS job_id, "+
			"h.profile_id AS profile_id, h.billing_ref AS billing_ref, "+
			"h.created_at AS hired_at, j.title AS job_title, "+
			"j.employer_name AS employer_name").
		Joins("JOIN "+models.Job{}.TableName()+" AS j ON j.id = h.job_id AND j.partition_id = h.partition_id").
		Where("h.partition_id IN ? AND h.profile_id NOT LIKE ?", partitions, models.DeletedApplicantPrefix+"%").
		Order("h.created_at DESC").
		Limit(200).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("ats: list hires: %w", err)
	}
	return rows, nil
}

type outboxRepository struct {
	datastore.BaseRepository[*models.OutboxMessage]
}

// NewOutboxRepository constructs an OutboxRepository.
func NewOutboxRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) OutboxRepository {
	return &outboxRepository{
		BaseRepository: datastore.NewBaseRepository[*models.OutboxMessage](
			ctx, dbPool, workMan, func() *models.OutboxMessage { return &models.OutboxMessage{} },
		),
	}
}

func (r *outboxRepository) ListPending(ctx context.Context, limit int) ([]*models.OutboxMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []*models.OutboxMessage
	err := r.Pool().DB(ctx, true).
		Where("status = ?", models.OutboxPending).
		Order("created_at ASC").
		Limit(limit).
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("ats: list pending outbox: %w", err)
	}
	return out, nil
}

// outboxTable is the delivery lease over ats_outbox (pkg/leasedoutbox).
var outboxTable = leasedoutbox.Table{
	Name: models.OutboxMessage{}.TableName(), MaxAttempts: 8,
	// A row failed for good at claim time is final too: drop the invite link.
	OnExhausted: map[string]any{"payload_json": redactInviteURL(gorm.Expr("TRUE"))},
}

func (r *outboxRepository) Claim(ctx context.Context, limit int, lease time.Duration) ([]*models.OutboxMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []*models.OutboxMessage
	if err := outboxTable.Claim(r.Pool().DB(ctx, false), util.IDString(), lease, limit, &out); err != nil {
		return nil, fmt.Errorf("ats: %w", err)
	}
	return out, nil
}

func (r *outboxRepository) CreateClaimed(ctx context.Context, msg *models.OutboxMessage, lease time.Duration) error {
	until, err := leasedoutbox.LeaseUntil(r.Pool().DB(ctx, false), lease)
	if err != nil {
		return fmt.Errorf("ats: outbox lease: %w", err)
	}
	msg.Status = models.OutboxSending
	msg.ClaimToken = util.IDString()
	msg.LeaseUntil = &until
	msg.Attempts = 1
	return r.Create(ctx, msg)
}

func (r *outboxRepository) CreateFor(ctx context.Context, msg *models.OutboxMessage) error {
	if msg.TenantID == "" || msg.PartitionID == "" {
		return fmt.Errorf("%w: outbox row needs its partition", models.ErrInvalid)
	}
	return r.Create(SystemScope(ctx, "outbox intent in the employer partition"), msg)
}

func (r *outboxRepository) Renew(ctx context.Context, id, claimToken string, lease time.Duration) error {
	return outboxErr(outboxTable.Renew(r.Pool().DB(ctx, false), id, claimToken, lease))
}

// MarkSent closes a row the caller holds after a successful delivery.
func (r *outboxRepository) MarkSent(ctx context.Context, id, claimToken string) error {
	return outboxErr(outboxTable.MarkSent(r.Pool().DB(ctx, false), id, claimToken, map[string]any{
		"payload_json": redactInviteURL(gorm.Expr("TRUE")),
	}))
}

// redactInviteURL drops the link (a credential) from a workspace invite's
// or a post-intake reply's stored payload once its delivery is final (when
// is true): sent, or failed for good. Other kinds keep their payload.
func redactInviteURL(when clause.Expr) clause.Expr {
	return gorm.Expr("CASE WHEN kind = ? AND (?) THEN (payload_json::jsonb - 'invite_url')::text "+
		"WHEN kind = ? AND (?) THEN (payload_json::jsonb - 'link')::text ELSE payload_json END",
		models.OutboxKindWorkspaceInvite, when, models.OutboxKindPostIntakeReply, when)
}

// MarkFailed returns a held row to pending, due after retryAfter, or fails it
// once the claims have used up the attempt ceiling.
func (r *outboxRepository) MarkFailed(ctx context.Context, id, claimToken string, retryAfter time.Duration) error {
	return outboxErr(outboxTable.MarkFailed(r.Pool().DB(ctx, false), id, claimToken, retryAfter, map[string]any{
		"payload_json": redactInviteURL(gorm.Expr("attempts >= ?", outboxTable.MaxAttempts)),
	}))
}

func outboxErr(err error) error {
	if errors.Is(err, leasedoutbox.ErrNotHeld) {
		return fmt.Errorf("%w: %w", models.ErrNotFound, err)
	}
	return err
}

type aiRunRepository struct {
	datastore.BaseRepository[*models.AiRun]
}

// NewAiRunRepository constructs an AiRunRepository.
func NewAiRunRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) AiRunRepository {
	return &aiRunRepository{
		BaseRepository: datastore.NewBaseRepository[*models.AiRun](
			ctx, dbPool, workMan, func() *models.AiRun { return &models.AiRun{} },
		),
	}
}
