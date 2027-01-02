package repository

import (
	"context"
	"errors"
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

// CreditUse is the entitlement change written with a post change: spending
// a credit bought by PromptID (the checkout paid for the post), else any
// unused one of Days, with Effect what it does to the post
// (models.CreditPutUp or models.CreditExtended); with Revoke set,
// withdrawing that spent credit (a refund undoing what it did;
// ErrCreditWithdrawn when it was withdrawn already); or, with FreeClaimKeys
// set, claiming the poster's free post for it (ErrFreePostUsed). Run is
// the post's run (models.Post.Runs) after the change, recorded on the
// credit spent.
type CreditUse struct {
	PromptID      string
	Days          int
	Effect        string
	Run           int
	Revoke        string
	FreeClaimKeys []string
}

// SpentCredit is a spent, not yet withdrawn credit of a checkout.
type SpentCredit struct {
	ID     string
	PostID string
	Effect string
	Days   int
	Run    int
}

// ErrFreePostUsed: the poster identity has had its free post.
var ErrFreePostUsed = fmt.Errorf("%w: your free post is used; choose a paid post", models.ErrPrecondition)

// ErrNoCredit: no unused credit matched.
var ErrNoCredit = fmt.Errorf("%w: no unused post credit", models.ErrPrecondition)

// notReservedSQL excludes credits bought by a checkout another post still
// waits on (that post's own payment, applied to it when fulfilled): a
// credit picked by length must not take it. The placeholder is the post
// being changed ("" for none).
const notReservedSQL = `NOT EXISTS (SELECT 1 FROM ats_posts wp WHERE wp.pending_prompt_id = ats_post_credits.prompt_id
 AND wp.pending_prompt_id <> '' AND wp.deleted_at IS NULL AND wp.job_id <> ?)`

// spendCredit marks one unused, unrevoked credit of the poster used by
// postID: bought by use.PromptID when set, else the oldest of use.Days
// that no other waiting post's checkout bought.
func spendCredit(tx *gorm.DB, poster, postID string, use CreditUse, now time.Time) error {
	if use.Revoke != "" {
		return revokeCredit(tx, use.Revoke, now)
	}
	switch use.Effect {
	case models.CreditPutUp, models.CreditExtended:
	default:
		return fmt.Errorf("ats: post credit use with unknown effect %q", use.Effect)
	}
	for attempt := 0; attempt < 16; attempt++ {
		q := tx.Session(&gorm.Session{NewDB: true}).Model(&models.PostCredit{}).
			Where("poster_profile_id = ? AND post_id = '' AND revoked_at IS NULL", poster)
		if use.PromptID != "" {
			q = q.Where("prompt_id = ?", use.PromptID)
		} else {
			q = q.Where("days = ?", use.Days).Where(notReservedSQL, postID)
		}
		var ids []string
		if err := q.Order("created_at, seq").Limit(16).Pluck("id", &ids).Error; err != nil {
			return fmt.Errorf("ats: pick post credit: %w", err)
		}
		if len(ids) == 0 {
			return ErrNoCredit
		}
		for _, id := range ids {
			cond := "id = ? AND poster_profile_id = ? AND post_id = '' AND revoked_at IS NULL"
			args := []any{postID, now, use.Effect, use.Run, now, id, poster}
			if use.PromptID != "" {
				cond += " AND prompt_id = ?"
				args = append(args, use.PromptID)
			} else {
				cond += " AND days = ? AND " + notReservedSQL
				args = append(args, use.Days, postID)
			}
			res := tx.Exec("UPDATE ats_post_credits SET post_id = ?, used_at = ?, effect = ?, run = ?, modified_at = ?, version = version + 1 WHERE "+cond, args...)
			if res.Error != nil {
				return fmt.Errorf("ats: use post credit: %w", res.Error)
			}
			if res.RowsAffected == 1 {
				return nil
			}
		}
	}
	return ErrNoCredit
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
		Where(notReservedSQL, "").Group("days").Scan(&rows).Error; err != nil {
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

// revokeCredit withdraws credit id (ErrConflict when already withdrawn).
func revokeCredit(tx *gorm.DB, id string, now time.Time) error {
	res := tx.Exec("UPDATE ats_post_credits SET revoked_at = ?, modified_at = ?, version = version + 1 WHERE id = ? AND revoked_at IS NULL",
		now, now, id)
	if res.Error != nil {
		return fmt.Errorf("ats: revoke post credit: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrCreditWithdrawn
	}
	return nil
}

// ErrCreditWithdrawn: the credit was withdrawn already (by an earlier
// record of the same refund, with its post change).
var ErrCreditWithdrawn = fmt.Errorf("%w: credit already withdrawn", models.ErrConflict)

func (r *postRepository) SpentCredits(ctx context.Context, part Partition, promptID string) ([]SpentCredit, error) {
	var spent []SpentCredit
	if err := r.db(ctx, part, false).Model(&models.PostCredit{}).Select("id, post_id, effect, days, run").
		Where("prompt_id = ? AND post_id <> '' AND revoked_at IS NULL", promptID).
		Order("seq").Scan(&spent).Error; err != nil {
		return nil, fmt.Errorf("ats: spent credits: %w", err)
	}
	return spent, nil
}

func (r *postRepository) RevokeCredit(ctx context.Context, part Partition, id string, now time.Time) error {
	err := revokeCredit(r.db(ctx, part, false), id, now)
	if errors.Is(err, ErrCreditWithdrawn) {
		return nil
	}
	return err
}

func (r *postRepository) RevokeUnusedCredits(ctx context.Context, part Partition, promptID string, now time.Time) error {
	if err := r.db(ctx, part, false).Exec("UPDATE ats_post_credits SET revoked_at = ?, modified_at = ?, version = version + 1 WHERE prompt_id = ? AND post_id = '' AND revoked_at IS NULL",
		now, now, promptID).Error; err != nil {
		return fmt.Errorf("ats: revoke unused post credits: %w", err)
	}
	return nil
}

func (r *postRepository) DueForReminder(ctx context.Context, now, before time.Time, after ReminderCursor, limit int) ([]PostedJob, error) {
	db := r.pool.DB(SystemScope(ctx, "posts: expiry reminders"), false)
	q := db.Where("closed_reason = '' AND expires_at > ? AND expires_at <= ? AND (reminder_for IS NULL OR reminder_for <> expires_at)", now, before)
	if after.JobID != "" {
		q = q.Where("(expires_at, job_id) > (?, ?)", after.ExpiresAt, after.JobID)
	}
	var posts []*models.Post
	if err := q.Order("expires_at, job_id").Limit(limit).Find(&posts).Error; err != nil {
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

func (r *postRepository) PosterLoad(ctx context.Context, poster string, since time.Time) (int64, int64, int64, error) {
	db := r.pool.DB(SystemScope(ctx, "posts: poster limits"), false)
	var open, recent, waiting int64
	if err := db.Model(&models.Post{}).Where("poster_profile_id = ? AND closed_reason = ''", poster).Count(&open).Error; err != nil {
		return 0, 0, 0, fmt.Errorf("ats: count running posts: %w", err)
	}
	if err := db.Model(&models.Post{}).Where("poster_profile_id = ? AND created_at >= ? AND closed_reason <> ?", poster, since, models.PostUnpaid).
		Count(&recent).Error; err != nil {
		return 0, 0, 0, fmt.Errorf("ats: count new posts: %w", err)
	}
	if err := db.Model(&models.Post{}).Where("poster_profile_id = ? AND closed_reason = ?", poster, models.PostUnpaid).
		Count(&waiting).Error; err != nil {
		return 0, 0, 0, fmt.Errorf("ats: count posts awaiting payment: %w", err)
	}
	return open, recent, waiting, nil
}

func (r *postRepository) PurgeUnpaid(ctx context.Context, before time.Time, limit int) (int, error) {
	db := r.pool.DB(SystemScope(ctx, "posts: purge abandoned unpaid posts"), false)
	var posts []*models.Post
	if err := db.Where("closed_reason = ? AND COALESCE(pending_since, created_at) < ?", models.PostUnpaid, before).
		Order("COALESCE(pending_since, created_at)").Limit(limit).Find(&posts).Error; err != nil {
		return 0, fmt.Errorf("ats: unpaid posts: %w", err)
	}
	n := 0
	for _, p := range posts {
		err := db.Transaction(func(tx *gorm.DB) error {
			// Only while it still waits on the same checkout (a payment may
			// have put it up since, or a new checkout been opened for it).
			res := tx.Exec("UPDATE ats_posts SET deleted_at = ?, version = version + 1 WHERE id = ? AND closed_reason = ? AND version = ? AND deleted_at IS NULL",
				time.Now().UTC(), p.ID, models.PostUnpaid, p.Version)
			if res.Error != nil {
				return fmt.Errorf("ats: delete unpaid post: %w", res.Error)
			}
			if res.RowsAffected == 0 {
				return nil
			}
			if err := tx.Exec("UPDATE ats_jobs SET deleted_at = ?, version = version + 1 WHERE id = ? AND origin = ? AND deleted_at IS NULL",
				time.Now().UTC(), p.JobID, models.OriginPost).Error; err != nil {
				return fmt.Errorf("ats: delete unpaid post job: %w", err)
			}
			n++
			return nil
		})
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
