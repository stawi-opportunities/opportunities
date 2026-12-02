package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/tenancy"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// PostLimits bound new posts: per poster per day, open per poster, and
// site-wide per day.
type PostLimits struct {
	PerPosterPerDay int64
	OpenPerPoster   int64
	GlobalPerDay    int64
}

// PostedJob is a post with its job.
type PostedJob struct {
	Job  *models.Job
	Post *models.Post
}

// PostRepository stores free job posts (a Job of origin "post" and its
// Post row) in the Stawi CV partition, the registry partition every Stawi
// CV user's token names. Every read filters by the poster, except the
// expiry sweep.
type PostRepository interface {
	// Create checks the limits and inserts the job, the post and the
	// listing's outbox row in one transaction, under one lock so parallel
	// creates cannot pass a limit together. ErrRateLimited beyond a limit.
	Create(ctx context.Context, pj PostedJob, msg *models.OutboxMessage, limits PostLimits, now time.Time) error
	// Get is the poster's post jobID, or nil.
	Get(ctx context.Context, posterProfileID, jobID string) (*PostedJob, error)
	// ListForPoster is the poster's posts, newest first.
	ListForPoster(ctx context.Context, posterProfileID string, page Page) ([]PostedJob, error)
	// Save writes jobFields of the job and postFields of the post (each
	// optimistically on its version) and records msg, in one transaction.
	// ErrConflict when either changed since it was read.
	// When reopenLimit > 0 the post is being put back up (a renewal after
	// expiry): the poster's other running posts are counted under the
	// create lock first, and ErrRateLimited is returned at the limit.
	Save(ctx context.Context, pj PostedJob, jobFields, postFields []string, msg *models.OutboxMessage, reopenLimit int64) error
	// DueForExpiry is up to limit running posts whose expiry passed.
	DueForExpiry(ctx context.Context, now time.Time, limit int) ([]PostedJob, error)
	// Registry is the partition posts live in.
	Registry() Registry
}

type postRepository struct {
	pool     pool.Pool
	registry Registry
}

// NewPostRepository constructs a PostRepository over the registry partition.
func NewPostRepository(dbPool pool.Pool, registry Registry) PostRepository {
	return &postRepository{pool: dbPool, registry: registry}
}

func (r *postRepository) Registry() Registry { return r.registry }

// db binds the registry partition: queries see only its rows.
func (r *postRepository) db(ctx context.Context, readOnly bool) *gorm.DB {
	return r.pool.DB(tenancy.WithClaims(ctx, &tenancy.Claims{
		TenantID:     r.registry.TenantID,
		PartitionIDs: []string{r.registry.PartitionID},
	}), readOnly)
}

func (r *postRepository) stamp(m *data.BaseModel) {
	m.TenantID, m.PartitionID = r.registry.TenantID, r.registry.PartitionID
}

// postCreateLock serialises every post create's limit check and insert.
const postCreateLock = "ats:post:create"

func (r *postRepository) Create(ctx context.Context, pj PostedJob, msg *models.OutboxMessage, limits PostLimits, now time.Time) error {
	if r.registry.TenantID == "" || r.registry.PartitionID == "" {
		return fmt.Errorf("%w: posting partition not configured", models.ErrUnavailable)
	}
	return r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", postCreateLock).Error; err != nil {
			return fmt.Errorf("ats: post create lock: %w", err)
		}
		since := now.Add(-24 * time.Hour)
		poster := pj.Post.PosterProfileID
		var mine, open, all int64
		if err := tx.Model(&models.Post{}).Where("poster_profile_id = ? AND created_at >= ?", poster, since).
			Count(&mine).Error; err != nil {
			return fmt.Errorf("ats: count posts: %w", err)
		}
		if mine >= limits.PerPosterPerDay {
			return fmt.Errorf("%w: at most %d new posts a day; try again tomorrow", models.ErrRateLimited, limits.PerPosterPerDay)
		}
		if err := tx.Model(&models.Post{}).Where("poster_profile_id = ? AND closed_reason = ''", poster).
			Count(&open).Error; err != nil {
			return fmt.Errorf("ats: count open posts: %w", err)
		}
		if open >= limits.OpenPerPoster {
			return fmt.Errorf("%w: at most %d posts running at once; close one first", models.ErrRateLimited, limits.OpenPerPoster)
		}
		if err := tx.Model(&models.Post{}).Where("created_at >= ?", since).Count(&all).Error; err != nil {
			return fmt.Errorf("ats: count all posts: %w", err)
		}
		if all >= limits.GlobalPerDay {
			return fmt.Errorf("%w: too many new posts today; try again tomorrow", models.ErrRateLimited)
		}
		r.stamp(&pj.Job.BaseModel)
		if err := tx.Create(pj.Job).Error; err != nil {
			return fmt.Errorf("ats: create post job: %w", err)
		}
		pj.Post.JobID = pj.Job.ID
		r.stamp(&pj.Post.BaseModel)
		if err := tx.Create(pj.Post).Error; err != nil {
			return fmt.Errorf("ats: create post: %w", err)
		}
		if msg != nil {
			r.stamp(&msg.BaseModel)
			if err := tx.Create(msg).Error; err != nil {
				return fmt.Errorf("ats: record listing: %w", err)
			}
		}
		return nil
	})
}

func (r *postRepository) Get(ctx context.Context, posterProfileID, jobID string) (*PostedJob, error) {
	db := r.db(ctx, true)
	p, err := first[models.Post](db.Where("job_id = ? AND poster_profile_id = ?", jobID, posterProfileID))
	if err != nil {
		return nil, fmt.Errorf("ats: get post: %w", err)
	}
	if p == nil {
		return nil, nil
	}
	j, err := first[models.Job](r.db(ctx, true).Where("id = ? AND origin = ?", jobID, models.OriginPost))
	if err != nil {
		return nil, fmt.Errorf("ats: get post job: %w", err)
	}
	if j == nil {
		return nil, nil
	}
	return &PostedJob{Job: j, Post: p}, nil
}

func (r *postRepository) ListForPoster(ctx context.Context, posterProfileID string, page Page) ([]PostedJob, error) {
	var posts []*models.Post
	q := r.db(ctx, true).Where("poster_profile_id = ?", posterProfileID)
	if page.AfterID != "" {
		q = q.Where("job_id < ?", page.AfterID)
	}
	limit := page.Limit
	if limit <= 0 || limit > 501 {
		limit = 50
	}
	if err := q.Order("job_id DESC").Limit(limit).Find(&posts).Error; err != nil {
		return nil, fmt.Errorf("ats: list posts: %w", err)
	}
	return r.withJobs(ctx, posts)
}

func (r *postRepository) withJobs(ctx context.Context, posts []*models.Post) ([]PostedJob, error) {
	if len(posts) == 0 {
		return nil, nil
	}
	ids := make([]string, len(posts))
	for i, p := range posts {
		ids[i] = p.JobID
	}
	var jobs []*models.Job
	if err := r.db(ctx, true).Where("id IN ? AND origin = ?", ids, models.OriginPost).Find(&jobs).Error; err != nil {
		return nil, fmt.Errorf("ats: post jobs: %w", err)
	}
	byID := make(map[string]*models.Job, len(jobs))
	for _, j := range jobs {
		byID[j.ID] = j
	}
	out := make([]PostedJob, 0, len(posts))
	for _, p := range posts {
		if j := byID[p.JobID]; j != nil {
			out = append(out, PostedJob{Job: j, Post: p})
		}
	}
	return out, nil
}

func (r *postRepository) Save(ctx context.Context, pj PostedJob, jobFields, postFields []string, msg *models.OutboxMessage, reopenLimit int64) error {
	return r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if reopenLimit > 0 {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", postCreateLock).Error; err != nil {
				return fmt.Errorf("ats: post create lock: %w", err)
			}
			var open int64
			if err := tx.Model(&models.Post{}).Where("poster_profile_id = ? AND closed_reason = '' AND job_id <> ?",
				pj.Post.PosterProfileID, pj.Post.JobID).Count(&open).Error; err != nil {
				return fmt.Errorf("ats: count open posts: %w", err)
			}
			if open >= reopenLimit {
				return fmt.Errorf("%w: at most %d posts running at once; close one first", models.ErrRateLimited, reopenLimit)
			}
		}
		if len(jobFields) > 0 {
			if err := updateVersioned(tx, pj.Job, jobFields); err != nil {
				return err
			}
		}
		if len(postFields) > 0 {
			if err := updateVersioned(tx, pj.Post, postFields); err != nil {
				return err
			}
		}
		if msg != nil {
			msg.TenantID, msg.PartitionID = pj.Job.TenantID, pj.Job.PartitionID
			if err := tx.Create(msg).Error; err != nil {
				return fmt.Errorf("ats: record listing change: %w", err)
			}
		}
		return nil
	})
}

func (r *postRepository) DueForExpiry(ctx context.Context, now time.Time, limit int) ([]PostedJob, error) {
	var posts []*models.Post
	// Read from the primary: replicas racing on one post should see the
	// latest version (a stale read only loses the version race and logs).
	if err := r.db(ctx, false).Where("closed_reason = '' AND expires_at <= ?", now).
		Order("expires_at").Limit(limit).Find(&posts).Error; err != nil {
		return nil, fmt.Errorf("ats: posts due for expiry: %w", err)
	}
	return r.withJobs(ctx, posts)
}
