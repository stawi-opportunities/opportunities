package repository

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// PostEntitlement is what puts a new post up, written with it in one
// transaction: the free post (its claim keys), a credit of Days, or
// nothing (the post waits for its payment).
type PostEntitlement struct {
	// FreeClaimKeys are the poster identity's claim key hashes: inserting
	// any that exists already fails the create with ErrFreePostUsed.
	FreeClaimKeys []string
	// CreditDays uses one of the poster's unused credits of that length
	// (ErrNoCredit when there is none).
	CreditDays int
}

// CreditUse spends a credit on an existing post: one bought by PromptID
// (the checkout paid for the post), else any unused one of Days.
type CreditUse struct {
	PromptID string
	Days     int
}

// ErrFreePostUsed: the poster identity has had its free post.
var ErrFreePostUsed = fmt.Errorf("%w: your free post is used; choose a paid post", models.ErrPrecondition)

// ErrNoCredit: no unused credit matched.
var ErrNoCredit = fmt.Errorf("%w: no unused post credit", models.ErrPrecondition)

// spendCredit marks one unused, unrevoked credit of the poster used by
// postID: bought by use.PromptID when set, else the oldest of use.Days.
func spendCredit(tx *gorm.DB, poster, postID string, use CreditUse, now time.Time) error {
	q := tx.Session(&gorm.Session{NewDB: true}).Model(&models.PostCredit{}).
		Where("poster_profile_id = ? AND post_id = '' AND revoked_at IS NULL", poster)
	if use.PromptID != "" {
		q = q.Where("prompt_id = ?", use.PromptID)
	} else {
		q = q.Where("days = ?", use.Days)
	}
	var ids []string
	if err := q.Order("created_at, seq").Limit(1).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("ats: pick post credit: %w", err)
	}
	if len(ids) == 0 {
		return ErrNoCredit
	}
	res := tx.Exec("UPDATE ats_post_credits SET post_id = ?, used_at = ?, modified_at = ?, version = version + 1 WHERE id = ? AND post_id = ''",
		postID, now, now, ids[0])
	if res.Error != nil {
		return fmt.Errorf("ats: use post credit: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNoCredit
	}
	return nil
}

// insertFreeClaims claims the poster identity's free post for postID.
func insertFreeClaims(tx *gorm.DB, part Partition, poster, postID string, keys []string) error {
	claims := make([]*models.PostFreeClaim, len(keys))
	for i, k := range keys {
		c := &models.PostFreeClaim{KeyHash: k, PosterProfileID: poster, PostID: postID}
		c.TenantID, c.PartitionID = part.TenantID, part.PartitionID
		claims[i] = c
	}
	res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claims)
	if res.Error != nil {
		return fmt.Errorf("ats: claim free post: %w", res.Error)
	}
	if res.RowsAffected != int64(len(claims)) {
		return ErrFreePostUsed
	}
	return nil
}

func (r *postRepository) FreePostClaimed(ctx context.Context, keys []string) (bool, error) {
	if len(keys) == 0 {
		return false, nil
	}
	var n int64
	if err := r.pool.DB(SystemScope(ctx, "posts: free post check"), false).Model(&models.PostFreeClaim{}).
		Where("key_hash IN ?", keys).Count(&n).Error; err != nil {
		return false, fmt.Errorf("ats: free post check: %w", err)
	}
	return n > 0, nil
}

func (r *postRepository) GrantCredits(ctx context.Context, part Partition, credits []*models.PostCredit) error {
	if len(credits) == 0 {
		return nil
	}
	for _, c := range credits {
		c.TenantID, c.PartitionID = part.TenantID, part.PartitionID
	}
	// A retried fulfilment grants nothing twice: (prompt_id, seq) is unique.
	if err := r.db(ctx, part, false).Clauses(clause.OnConflict{DoNothing: true}).Create(&credits).Error; err != nil {
		return fmt.Errorf("ats: grant post credits: %w", err)
	}
	return nil
}

func (r *postRepository) UnusedCredits(ctx context.Context, part Partition, poster string) (map[int]int, error) {
	var rows []struct {
		Days int
		N    int
	}
	if err := r.db(ctx, part, false).Model(&models.PostCredit{}).Select("days, count(*) AS n").
		Where("poster_profile_id = ? AND post_id = '' AND revoked_at IS NULL", poster).
		Group("days").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("ats: unused post credits: %w", err)
	}
	out := make(map[int]int, len(rows))
	for _, row := range rows {
		out[row.Days] = row.N
	}
	return out, nil
}

func (r *postRepository) CreditUsedOn(ctx context.Context, part Partition, promptID, postID string) (bool, error) {
	var n int64
	if err := r.db(ctx, part, false).Model(&models.PostCredit{}).
		Where("prompt_id = ? AND post_id = ?", promptID, postID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("ats: post credit use: %w", err)
	}
	return n > 0, nil
}

func (r *postRepository) PendingFor(ctx context.Context, part Partition, promptID string) (*PostedJob, error) {
	p, err := first[models.Post](r.db(ctx, part, false).Where("pending_prompt_id = ?", promptID))
	if err != nil {
		return nil, fmt.Errorf("ats: post pending payment: %w", err)
	}
	if p == nil {
		return nil, nil
	}
	j, err := first[models.Job](r.db(ctx, part, false).Where("id = ? AND origin = ?", p.JobID, models.OriginPost))
	if err != nil {
		return nil, fmt.Errorf("ats: post job: %w", err)
	}
	if j == nil {
		return nil, nil
	}
	return &PostedJob{Job: j, Post: p}, nil
}

func (r *postRepository) RevokeCredits(ctx context.Context, part Partition, promptID string, now time.Time) ([]string, error) {
	var used []string
	err := r.db(ctx, part, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.PostCredit{}).Where("prompt_id = ? AND post_id <> ''", promptID).
			Distinct("post_id").Pluck("post_id", &used).Error; err != nil {
			return fmt.Errorf("ats: refunded credits' posts: %w", err)
		}
		if err := tx.Exec("UPDATE ats_post_credits SET revoked_at = ?, modified_at = ?, version = version + 1 WHERE prompt_id = ? AND revoked_at IS NULL",
			now, now, promptID).Error; err != nil {
			return fmt.Errorf("ats: revoke post credits: %w", err)
		}
		return nil
	})
	return used, err
}

func (r *postRepository) DueForReminder(ctx context.Context, now, before time.Time, limit int) ([]PostedJob, error) {
	db := r.pool.DB(SystemScope(ctx, "posts: expiry reminders"), false)
	var posts []*models.Post
	if err := db.Where("closed_reason = '' AND expires_at > ? AND expires_at <= ? AND (reminder_for IS NULL OR reminder_for <> expires_at)", now, before).
		Order("expires_at").Limit(limit).Find(&posts).Error; err != nil {
		return nil, fmt.Errorf("ats: posts due for a reminder: %w", err)
	}
	return withJobs(db, posts)
}

func (r *postRepository) PostOfPayment(ctx context.Context, part Partition, promptID string) (string, error) {
	var ids []string
	if err := r.db(ctx, part, false).Model(&models.PostCredit{}).
		Where("prompt_id = ? AND post_id <> ''", promptID).Order("seq").Limit(1).Pluck("post_id", &ids).Error; err != nil {
		return "", fmt.Errorf("ats: post of payment: %w", err)
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}
