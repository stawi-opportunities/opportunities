package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/tenancy"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// DraftLimits bound drafts made from messages: per phone per day and
// site-wide per day.
type DraftLimits struct {
	PerPhonePerDay int64
	GlobalPerDay   int64
}

// PostDraftRepository stores job posts sent by message, in the registry
// partition, until the sender confirms them on the site.
type PostDraftRepository interface {
	// Create stores d and its reply (an outbox row) in one transaction,
	// under the limits. A message already stored (same SourceMessageID)
	// returns created false and stores nothing.
	Create(ctx context.Context, d *models.PostDraft, reply *models.OutboxMessage, limits DraftLimits, now time.Time) (created bool, err error)
	// RecordHelpReply stores a how-to reply to a sender (no draft), once
	// per source message, unless the sender (a number, or "c:<contact id>")
	// had perPhone of them in the last day or all senders had global: then
	// it stores nothing (stored false).
	RecordHelpReply(ctx context.Context, reply *models.OutboxMessage, phone string, perPhone, global int64, now time.Time) (stored bool, err error)
	// PurgeExpired deletes drafts that expired before t (they hold a
	// phone number and the message text).
	PurgeExpired(ctx context.Context, before time.Time) (int64, error)
	// Open is the unexpired draft whose token hashes to tokenHash, or nil.
	Open(ctx context.Context, tokenHash string, now time.Time) (*models.PostDraft, error)
	// Claim records profileID as the draft's poster; a draft claimed by
	// someone else is not claimed again (ErrNotFound).
	Claim(ctx context.Context, id, profileID string, now time.Time) error
}

type postDraftRepository struct {
	pool     pool.Pool
	registry Registry
}

// NewPostDraftRepository constructs a PostDraftRepository over the
// registry partition.
func NewPostDraftRepository(dbPool pool.Pool, registry Registry) PostDraftRepository {
	return &postDraftRepository{pool: dbPool, registry: registry}
}

func (r *postDraftRepository) db(ctx context.Context, readOnly bool) *gorm.DB {
	return r.pool.DB(tenancy.WithClaims(ctx, &tenancy.Claims{
		TenantID:     r.registry.TenantID,
		PartitionIDs: []string{r.registry.PartitionID},
	}), readOnly)
}

const draftCreateLock = "ats:post-draft:create"

func (r *postDraftRepository) Create(ctx context.Context, d *models.PostDraft, reply *models.OutboxMessage, limits DraftLimits, now time.Time) (bool, error) {
	if r.registry.TenantID == "" || r.registry.PartitionID == "" {
		return false, fmt.Errorf("%w: posting partition not configured", models.ErrUnavailable)
	}
	created := false
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", draftCreateLock).Error; err != nil {
			return fmt.Errorf("ats: draft create lock: %w", err)
		}
		var seen int64
		if err := tx.Model(&models.PostDraft{}).Where("source_message_id = ?", d.SourceMessageID).Count(&seen).Error; err != nil {
			return fmt.Errorf("ats: draft lookup: %w", err)
		}
		if seen > 0 {
			return nil
		}
		since := now.Add(-24 * time.Hour)
		var mine, all int64
		bySender := tx.Model(&models.PostDraft{}).Where("phone = ? AND contact_id = '' AND created_at >= ?", d.Phone, since)
		if d.ContactID != "" {
			bySender = tx.Model(&models.PostDraft{}).Where("contact_id = ? AND created_at >= ?", d.ContactID, since)
		}
		if err := bySender.Count(&mine).Error; err != nil {
			return fmt.Errorf("ats: count drafts: %w", err)
		}
		if mine >= limits.PerPhonePerDay {
			return fmt.Errorf("%w: at most %d posts by message a day", models.ErrRateLimited, limits.PerPhonePerDay)
		}
		if err := tx.Model(&models.PostDraft{}).Where("created_at >= ?", since).Count(&all).Error; err != nil {
			return fmt.Errorf("ats: count all drafts: %w", err)
		}
		if all >= limits.GlobalPerDay {
			return fmt.Errorf("%w: too many posts by message today", models.ErrRateLimited)
		}
		d.TenantID, d.PartitionID = r.registry.TenantID, r.registry.PartitionID
		if err := tx.Create(d).Error; err != nil {
			return fmt.Errorf("ats: create draft: %w", err)
		}
		if reply != nil {
			reply.TenantID, reply.PartitionID = r.registry.TenantID, r.registry.PartitionID
			if err := tx.Create(reply).Error; err != nil {
				return fmt.Errorf("ats: record draft reply: %w", err)
			}
		}
		created = true
		return nil
	})
	return created, err
}

// HelpReplyKeyPrefix starts the idempotency key of a how-to reply to a
// sender (a number or "c:<contact id>"): "intake-help:<sender>:<message id>".
func HelpReplyKeyPrefix(phone string) string { return "intake-help:" + phone + ":" }

const helpReplyLock = "ats:post-draft:help"

func (r *postDraftRepository) RecordHelpReply(ctx context.Context, reply *models.OutboxMessage, phone string, perPhone, global int64, now time.Time) (bool, error) {
	stored := false
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", helpReplyLock).Error; err != nil {
			return fmt.Errorf("ats: help reply lock: %w", err)
		}
		since := now.Add(-24 * time.Hour)
		helps := tx.Model(&models.OutboxMessage{}).Where("kind = ? AND idempotency_key LIKE 'intake-help:%' AND created_at >= ?",
			models.OutboxKindPostIntakeReply, since)
		var all, mine, seen int64
		if err := helps.Session(&gorm.Session{}).Count(&all).Error; err != nil {
			return fmt.Errorf("ats: count help replies: %w", err)
		}
		if err := helps.Session(&gorm.Session{}).Where("idempotency_key LIKE ?", HelpReplyKeyPrefix(phone)+"%").Count(&mine).Error; err != nil {
			return fmt.Errorf("ats: count help replies: %w", err)
		}
		if err := tx.Model(&models.OutboxMessage{}).Where("idempotency_key = ?", reply.IdempotencyKey).Count(&seen).Error; err != nil {
			return fmt.Errorf("ats: help reply lookup: %w", err)
		}
		if seen > 0 || mine >= perPhone || all >= global {
			return nil
		}
		reply.TenantID, reply.PartitionID = r.registry.TenantID, r.registry.PartitionID
		if err := tx.Create(reply).Error; err != nil {
			return fmt.Errorf("ats: record help reply: %w", err)
		}
		stored = true
		return nil
	})
	return stored, err
}

func (r *postDraftRepository) PurgeExpired(ctx context.Context, before time.Time) (int64, error) {
	res := r.db(ctx, false).Where("expires_at < ?", before).Unscoped().Delete(&models.PostDraft{})
	if res.Error != nil {
		return 0, fmt.Errorf("ats: purge drafts: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *postDraftRepository) Open(ctx context.Context, tokenHash string, now time.Time) (*models.PostDraft, error) {
	d, err := first[models.PostDraft](r.db(ctx, true).Where("token_hash = ? AND expires_at > ?", tokenHash, now))
	if err != nil {
		return nil, fmt.Errorf("ats: open draft: %w", err)
	}
	return d, nil
}

func (r *postDraftRepository) Claim(ctx context.Context, id, profileID string, now time.Time) error {
	res := r.db(ctx, false).Table(models.PostDraft{}.TableName()).
		Where("id = ? AND (claimed_by = '' OR claimed_by = ?)", id, profileID).
		Updates(map[string]any{"claimed_by": profileID, "claimed_at": now, "modified_at": now})
	if res.Error != nil {
		return fmt.Errorf("ats: claim draft: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: draft", models.ErrNotFound)
	}
	return nil
}
