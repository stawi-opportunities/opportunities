package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/tenancy"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
)

// PostLimits bound new posts: per poster per day, open per poster, and
// site-wide per day.
type PostLimits struct {
	PerPosterPerDay int64
	OpenPerPoster   int64
	GlobalPerDay    int64
	// WaitingPerPoster caps the poster's posts awaiting payment (these
	// count toward no other limit: an abandoned checkout must not use up
	// the day's posts).
	WaitingPerPoster int64
	// RefuseSimilar refuses a post that looks like one the poster already
	// has up or awaiting payment (SimilarPostError).
	RefuseSimilar bool
}

// SimilarPostError refuses a create: the poster already has this job.
type SimilarPostError struct {
	// JobID is the post they have.
	JobID string
}

func (e *SimilarPostError) Error() string { return "ats: similar_post: " + e.JobID }

// similarRecent is how long after a post was made the same description
// alone marks another as the same job: its name or town was corrected.
const similarRecent = time.Hour

// findSimilar is the poster's newest post, up or awaiting payment, that
// looks like the same job as pj: the same occupation in the same place, or
// the same description within similarRecent. Nil when there is none.
func findSimilar(db *gorm.DB, pj PostedJob, now time.Time) (*PostedJob, error) {
	var posts []*models.Post
	if err := db.Where("poster_profile_id = ? AND ((closed_reason = '' AND expires_at > ?) OR closed_reason = ?)",
		pj.Post.PosterProfileID, now, models.PostUnpaid).
		Order("created_at DESC").Find(&posts).Error; err != nil {
		return nil, fmt.Errorf("ats: posts like this one: %w", err)
	}
	mine, err := withJobs(db, posts)
	if err != nil {
		return nil, err
	}
	for _, m := range mine {
		sameJob := sameText(m.Post.Occupation, pj.Post.Occupation) && m.Post.Country == pj.Post.Country &&
			sameText(m.Job.Location, pj.Job.Location)
		corrected := sameText(m.Job.Description, pj.Job.Description) && now.Sub(m.Post.CreatedAt) < similarRecent
		if sameJob || corrected {
			return &m, nil
		}
	}
	return nil, nil
}

// sameText compares what people type: case and spacing do not count.
func sameText(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// Partition is a tenancy partition rows are written in and read from.
type Partition struct {
	TenantID    string
	PartitionID string
}

// PostedJob is a post with its job (and the personal workspace they are
// in, filled in by the business layer).
type PostedJob struct {
	Job         *models.Job
	Post        *models.Post
	WorkspaceID string
}

// PostRepository stores free job posts (a Job of origin "post" and its
// Post row) in the poster's personal workspace partition. Every request
// read is bound to that partition and filters by the poster; the expiry
// sweep and the site-wide count read across partitions (SystemScope).
type PostRepository interface {
	// Create checks the poster's limits and inserts the job, the post and
	// the listing's outbox row in part, in one transaction, under one lock
	// so parallel creates cannot pass a limit together. ErrRateLimited
	// beyond a limit.
	// ent is written in the same transaction (the free post's claims, or
	// the credit it uses).
	Create(ctx context.Context, part Partition, pj PostedJob, msg *models.OutboxMessage, limits PostLimits, ent PostEntitlement, now time.Time) error
	// CountCreatedSince counts posts created since t across every poster.
	CountCreatedSince(ctx context.Context, since time.Time) (int64, error)
	// Get is the poster's post jobID in part, or nil.
	Get(ctx context.Context, part Partition, posterProfileID, jobID string) (*PostedJob, error)
	// FindSimilar is the post Create refuses pj for under
	// PostLimits.RefuseSimilar, or nil.
	FindSimilar(ctx context.Context, part Partition, pj PostedJob, now time.Time) (*PostedJob, error)
	// GetByJob is the post of job jobID in part (whoever posted it), or nil.
	GetByJob(ctx context.Context, part Partition, jobID string) (*models.Post, error)
	// ListForPoster is the poster's posts in part, newest first.
	ListForPoster(ctx context.Context, part Partition, posterProfileID string, page Page) ([]PostedJob, error)
	// Save writes jobFields of the job and postFields of the post (each
	// optimistically on its version) and records msg, in one transaction,
	// in the job's partition. ErrConflict when either changed since it was
	// read. When reopenLimit > 0 the post is being put back up (a renewal
	// after expiry): the poster's other running posts are counted under the
	// create lock first, and ErrRateLimited is returned at the limit.
	// When use is set, a credit is spent on the post in the same
	// transaction (ErrNoCredit when none matches).
	Save(ctx context.Context, pj PostedJob, jobFields, postFields []string, msg *models.OutboxMessage, reopenLimit int64, use *CreditUse) error
	// DueForExpiry is up to limit running posts whose expiry passed, in
	// any partition.
	DueForExpiry(ctx context.Context, now time.Time, limit int) ([]PostedJob, error)
	// Registry is the Stawi CV partition: posting is open to tokens for it.
	Registry() Registry

	// FreePostClaimed reports whether any of the identity keys has had
	// its free post (any partition).
	FreePostClaimed(ctx context.Context, keys []string) (bool, error)
	// GrantCredits records a paid checkout's credits in part (a credit
	// already granted is kept as it is).
	GrantCredits(ctx context.Context, part Partition, credits []*models.PostCredit) error
	// UnusedCredits counts the poster's usable credits by length in days.
	UnusedCredits(ctx context.Context, part Partition, poster string) (map[int]int, error)
	// CreditUsedOn reports whether a credit of promptID was spent on postID.
	CreditUsedOn(ctx context.Context, part Partition, promptID, postID string) (bool, error)
	// PosterLoad counts the poster's running posts and the posts they
	// created since since (every partition): the limits, checked before a
	// checkout is opened for a post (Create checks them again under lock).
	// Posts awaiting payment count only as waiting.
	PosterLoad(ctx context.Context, poster string, since time.Time) (open, created, waiting int64, err error)
	// PurgeUnpaid deletes up to limit posts (and their jobs) awaiting
	// their first payment whose latest checkout was opened before before:
	// abandoned checkouts. A payment that settles later still grants its
	// credit.
	PurgeUnpaid(ctx context.Context, before time.Time, limit int) (int, error)
	// PostOfPayment is the first post a credit of promptID was spent on,
	// or "".
	PostOfPayment(ctx context.Context, part Partition, promptID string) (string, error)
	// PendingFor is the post waiting on checkout promptID in part, or nil.
	PendingFor(ctx context.Context, part Partition, promptID string) (*PostedJob, error)
	// SpentCredits are promptID's spent credits not withdrawn yet, with
	// what each did to its post (a refund undoes them one by one, each
	// withdrawal written with its post change: CreditUse.Revoke).
	SpentCredits(ctx context.Context, part Partition, promptID string) ([]SpentCredit, error)
	// RevokeCredit withdraws one credit (already withdrawn: no-op).
	RevokeCredit(ctx context.Context, part Partition, id string, now time.Time) error
	// RevokeUnusedCredits withdraws promptID's unused credits.
	RevokeUnusedCredits(ctx context.Context, part Partition, promptID string, now time.Time) error
	// DueForReminder is up to limit running posts ending in (now, before]
	// whose current expiry was not reminded of yet, in any partition,
	// ordered by (expiry, job id) and starting after the cursor (zero: from
	// the first).
	DueForReminder(ctx context.Context, now, before time.Time, after ReminderCursor, limit int) ([]PostedJob, error)
}

// ReminderCursor is the last post a reminder page ended on.
type ReminderCursor struct {
	ExpiresAt time.Time
	JobID     string
}

type postRepository struct {
	pool     pool.Pool
	registry Registry
}

// NewPostRepository constructs a PostRepository; registry is the Stawi CV
// partition (whose users may post).
func NewPostRepository(dbPool pool.Pool, registry Registry) PostRepository {
	return &postRepository{pool: dbPool, registry: registry}
}

func (r *postRepository) Registry() Registry { return r.registry }

// db binds part: queries see only its rows.
func (r *postRepository) db(ctx context.Context, part Partition, readOnly bool) *gorm.DB {
	return r.pool.DB(tenancy.WithClaims(ctx, &tenancy.Claims{
		TenantID:     part.TenantID,
		PartitionIDs: []string{part.PartitionID},
	}), readOnly)
}

// postCreateLock is the optimistic guard key that serialises every post
// create's limit check and insert.
const postCreateLock = "ats:post:create"

func lockAndCountOpen(tx *gorm.DB, poster, exceptJobID string) (int64, error) {
	if err := dataguard.Claim(tx, postCreateLock); err != nil {
		return 0, fmt.Errorf("ats: post create claim: %w", err)
	}
	var open int64
	q := tx.Model(&models.Post{}).Where("poster_profile_id = ? AND closed_reason = ''", poster)
	if exceptJobID != "" {
		q = q.Where("job_id <> ?", exceptJobID)
	}
	if err := q.Count(&open).Error; err != nil {
		return 0, fmt.Errorf("ats: count open posts: %w", err)
	}
	return open, nil
}

func (r *postRepository) Create(ctx context.Context, part Partition, pj PostedJob, msg *models.OutboxMessage, limits PostLimits, ent PostEntitlement, now time.Time) error {
	if part.TenantID == "" || part.PartitionID == "" {
		return fmt.Errorf("%w: no workspace partition for the post", models.ErrUnavailable)
	}
	// One transaction sees every partition (the site-wide count) and writes
	// the rows into part explicitly. A system-scoped transaction is used,
	// not a second session for the count: under the create lock that
	// second session would wait for a free pool connection while every
	// other create holds one waiting for the lock.
	sys := r.pool.DB(SystemScope(ctx, "posts: create under the site-wide cap"), false)
	return sys.Transaction(func(tx *gorm.DB) error {
		poster := pj.Post.PosterProfileID
		open, err := lockAndCountOpen(tx, poster, "")
		if err != nil {
			return err
		}
		if limits.RefuseSimilar {
			if have, err := findSimilar(tx, pj, now); err != nil {
				return err
			} else if have != nil {
				return &SimilarPostError{JobID: have.Job.ID}
			}
		}
		if open >= limits.OpenPerPoster {
			return fmt.Errorf("%w: at most %d posts running at once; close one first", models.ErrRateLimited, limits.OpenPerPoster)
		}
		var mine int64
		if err := tx.Model(&models.Post{}).Where("poster_profile_id = ? AND created_at >= ? AND closed_reason <> ?", poster, now.Add(-24*time.Hour), models.PostUnpaid).
			Count(&mine).Error; err != nil {
			return fmt.Errorf("ats: count posts: %w", err)
		}
		if mine >= limits.PerPosterPerDay {
			return fmt.Errorf("%w: at most %d new posts a day; try again tomorrow", models.ErrRateLimited, limits.PerPosterPerDay)
		}
		if pj.Post.ClosedReason == models.PostUnpaid {
			var waiting int64
			if err := tx.Model(&models.Post{}).Where("poster_profile_id = ? AND closed_reason = ?", poster, models.PostUnpaid).
				Count(&waiting).Error; err != nil {
				return fmt.Errorf("ats: count posts awaiting payment: %w", err)
			}
			if waiting >= limits.WaitingPerPoster {
				return fmt.Errorf("%w: you have %d posts waiting for payment; pay for one or close it first", models.ErrRateLimited, waiting)
			}
		}
		var all int64
		if err := tx.Model(&models.Post{}).Where("created_at >= ? AND closed_reason <> ?", now.Add(-24*time.Hour), models.PostUnpaid).Count(&all).Error; err != nil {
			return fmt.Errorf("ats: count all posts: %w", err)
		}
		if all >= limits.GlobalPerDay {
			return fmt.Errorf("%w: too many new posts today; try again tomorrow", models.ErrRateLimited)
		}
		pj.Job.TenantID, pj.Job.PartitionID = part.TenantID, part.PartitionID
		if err := tx.Create(pj.Job).Error; err != nil {
			return fmt.Errorf("ats: create post job: %w", err)
		}
		pj.Post.JobID = pj.Job.ID
		pj.Post.TenantID, pj.Post.PartitionID = part.TenantID, part.PartitionID
		if err := tx.Create(pj.Post).Error; err != nil {
			return fmt.Errorf("ats: create post: %w", err)
		}
		if len(ent.FreeClaimKeys) > 0 {
			if err := insertFreeClaims(tx, part, poster, pj.Job.ID, ent.FreeClaimKeys); err != nil {
				return err
			}
		}
		if ent.CreditDays > 0 {
			if err := spendCredit(tx, poster, pj.Job.ID, CreditUse{Days: ent.CreditDays, Effect: models.CreditPutUp, Run: pj.Post.Runs}, now); err != nil {
				return err
			}
		}
		if msg != nil {
			msg.TenantID, msg.PartitionID = part.TenantID, part.PartitionID
			if err := tx.Create(msg).Error; err != nil {
				return fmt.Errorf("ats: record listing: %w", err)
			}
		}
		return settleKeyClaim(ctx, tx)
	})
}

func (r *postRepository) FindSimilar(ctx context.Context, part Partition, pj PostedJob, now time.Time) (*PostedJob, error) {
	return findSimilar(r.db(ctx, part, false), pj, now)
}

func (r *postRepository) CountCreatedSince(ctx context.Context, since time.Time) (int64, error) {
	return r.countAllSince(ctx, since)
}

// countAllSince counts posts in every partition, on the primary.
func (r *postRepository) countAllSince(ctx context.Context, since time.Time) (int64, error) {
	var n int64
	if err := r.pool.DB(SystemScope(ctx, "posts: site-wide daily cap"), false).Model(&models.Post{}).
		Where("created_at >= ? AND closed_reason <> ?", since, models.PostUnpaid).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("ats: count all posts: %w", err)
	}
	return n, nil
}

func (r *postRepository) Get(ctx context.Context, part Partition, posterProfileID, jobID string) (*PostedJob, error) {
	p, err := first[models.Post](r.db(ctx, part, true).Where("job_id = ? AND poster_profile_id = ?", jobID, posterProfileID))
	if err != nil {
		return nil, fmt.Errorf("ats: get post: %w", err)
	}
	if p == nil {
		return nil, nil
	}
	j, err := first[models.Job](r.db(ctx, part, true).Where("id = ? AND origin = ?", jobID, models.OriginPost))
	if err != nil {
		return nil, fmt.Errorf("ats: get post job: %w", err)
	}
	if j == nil {
		return nil, nil
	}
	return &PostedJob{Job: j, Post: p}, nil
}

func (r *postRepository) GetByJob(ctx context.Context, part Partition, jobID string) (*models.Post, error) {
	p, err := first[models.Post](r.db(ctx, part, true).Where("job_id = ?", jobID))
	if err != nil {
		return nil, fmt.Errorf("ats: get post: %w", err)
	}
	return p, nil
}

func (r *postRepository) ListForPoster(ctx context.Context, part Partition, posterProfileID string, page Page) ([]PostedJob, error) {
	var posts []*models.Post
	q := r.db(ctx, part, true).Where("poster_profile_id = ?", posterProfileID)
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
	return withJobs(r.db(ctx, part, true), posts)
}

func withJobs(db *gorm.DB, posts []*models.Post) ([]PostedJob, error) {
	if len(posts) == 0 {
		return nil, nil
	}
	ids := make([]string, len(posts))
	for i, p := range posts {
		ids[i] = p.JobID
	}
	var jobs []*models.Job
	if err := db.Where("id IN ? AND origin = ?", ids, models.OriginPost).Find(&jobs).Error; err != nil {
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

func (r *postRepository) Save(ctx context.Context, pj PostedJob, jobFields, postFields []string, msg *models.OutboxMessage, reopenLimit int64, use *CreditUse) error {
	part := Partition{TenantID: pj.Job.TenantID, PartitionID: pj.Job.PartitionID}
	db := r.db(ctx, part, false)
	if settles(ctx) {
		// The idempotency key is outside the partition; every row written
		// here is addressed by its id or by part explicitly (as in Create).
		db = r.pool.DB(SystemScope(ctx, "posts: save and complete its idempotency key"), false)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if reopenLimit > 0 {
			open, err := lockAndCountOpen(tx, pj.Post.PosterProfileID, pj.Post.JobID)
			if err != nil {
				return err
			}
			if open >= reopenLimit {
				return fmt.Errorf("%w: at most %d posts running at once; close one first", models.ErrRateLimited, reopenLimit)
			}
		}
		switch {
		case use != nil && len(use.FreeClaimKeys) > 0:
			if err := insertFreeClaims(tx, part, pj.Post.PosterProfileID, pj.Post.JobID, use.FreeClaimKeys); err != nil {
				return err
			}
		case use != nil:
			if err := spendCredit(tx, pj.Post.PosterProfileID, pj.Post.JobID, *use, time.Now().UTC()); err != nil {
				return err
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
			msg.TenantID, msg.PartitionID = part.TenantID, part.PartitionID
			if err := tx.Create(msg).Error; err != nil {
				return fmt.Errorf("ats: record listing change: %w", err)
			}
		}
		return settleKeyClaim(ctx, tx)
	})
}

func (r *postRepository) DueForExpiry(ctx context.Context, now time.Time, limit int) ([]PostedJob, error) {
	// Every poster's partition: read from the primary so racing replicas
	// see the latest version (a stale read only loses the version race).
	db := r.pool.DB(SystemScope(ctx, "posts: expiry sweep"), false)
	var posts []*models.Post
	if err := db.Where("closed_reason = '' AND expires_at <= ?", now).
		Order("expires_at").Limit(limit).Find(&posts).Error; err != nil {
		return nil, fmt.Errorf("ats: posts due for expiry: %w", err)
	}
	return withJobs(r.pool.DB(SystemScope(ctx, "posts: expiry sweep"), false), posts)
}
