package repository

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// SeedRetirement records that a seed retirement (pkg/seeds/retired.json)
// was applied to one source. Seeds are insert-only, so a replaced source is
// paused by the setup Job exactly once; this row is what makes it once,
// whatever an operator does to the source afterwards (stop, start, edit).
type SeedRetirement struct {
	domain.BaseModel
	RetirementID string    `gorm:"column:retirement_id;type:varchar(64);not null;uniqueIndex:idx_seed_retirements_target,priority:1"`
	SourceType   string    `gorm:"column:source_type;type:varchar(50);not null;uniqueIndex:idx_seed_retirements_target,priority:2"`
	BaseURL      string    `gorm:"column:base_url;type:text;not null;uniqueIndex:idx_seed_retirements_target,priority:3"`
	Paused       bool      `gorm:"column:paused;not null;default:false"`
	AppliedAt    time.Time `gorm:"column:applied_at;not null"`
}

// TableName pins the table name.
func (SeedRetirement) TableName() string { return "seed_retirements" }

// SeedRetirementRepository applies seed retirements.
type SeedRetirementRepository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewSeedRetirementRepository returns a repository over db.
func NewSeedRetirementRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *SeedRetirementRepository {
	return &SeedRetirementRepository{db: db}
}

// BaseURLsOfType lists the base URLs of every source of engine type t.
func (r *SeedRetirementRepository) BaseURLsOfType(ctx context.Context, t domain.SourceType) ([]string, error) {
	var urls []string
	if err := r.db(ctx, true).Model(&domain.Source{}).Where("type = ?", t).Order("base_url").
		Pluck("base_url", &urls).Error; err != nil {
		return nil, fmt.Errorf("list %s sources: %w", t, err)
	}
	return urls, nil
}

// ApplyOnce applies retirement id to the (type, base_url) source the first
// time it is called for that pair: it records the application and pauses
// the source when it is still crawling (active, degraded or pending). Later
// calls do nothing, so an operator's later Stop/Start or re-activation
// sticks. A source that does not exist yet is not recorded (the retirement
// applies once it is seeded). It reports whether the source was paused.
func (r *SeedRetirementRepository) ApplyOnce(ctx context.Context, id string, t domain.SourceType, baseURL string, at time.Time) (bool, error) {
	paused := false
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		var src domain.Source
		res := tx.Where("type = ? AND base_url = ?", t, baseURL).Limit(1).Find(&src)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		rec := &SeedRetirement{RetirementID: id, SourceType: string(t), BaseURL: baseURL, AppliedAt: at}
		ins := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(rec)
		if ins.Error != nil {
			return ins.Error
		}
		if ins.RowsAffected == 0 {
			return nil // applied before
		}
		upd := tx.Model(&domain.Source{}).
			Where("id = ? AND status IN ?", src.ID, []domain.SourceStatus{domain.SourceActive, domain.SourceDegraded, domain.SourcePending}).
			Updates(withWaitCleared(map[string]any{"status": domain.SourcePaused, "last_stopped_at": at, "last_stopped_by": "seed-retire:" + id}))
		if upd.Error != nil {
			return upd.Error
		}
		paused = upd.RowsAffected == 1
		if paused {
			return tx.Model(rec).Update("paused", true).Error
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("apply seed retirement %s to %s %s: %w", id, t, baseURL, err)
	}
	return paused, nil
}

// ResumeRetired takes back retirement id for the (type, base_url) source: it
// resumes the source only while the retirement still holds it (status
// paused with last_stopped_by "seed-retire:<id>"), as an operator's Start
// would. A source paused or stopped for another reason, or changed since
// (any status change clears the marker), is left alone. The
// seed_retirements record stays, so the retirement is never applied again.
// It reports whether the source was resumed.
func (r *SeedRetirementRepository) ResumeRetired(ctx context.Context, id string, t domain.SourceType, baseURL string, at time.Time) (bool, error) {
	res := r.db(ctx, false).Model(&domain.Source{}).
		Where("type = ? AND base_url = ? AND status = ? AND last_stopped_by = ?", t, baseURL, domain.SourcePaused, "seed-retire:"+id).
		Updates(withWaitCleared(map[string]any{
			"status":               domain.SourceActive,
			"consecutive_failures": 0,
			"last_stopped_by":      "",
			"next_crawl_at":        at,
		}))
	if res.Error != nil {
		return false, fmt.Errorf("resume retired source %s %s (%s): %w", t, baseURL, id, res.Error)
	}
	return res.RowsAffected == 1, nil
}

// PausedBy reports whether a seed retirement paused the (type, base_url)
// source (a seed_retirements record with paused set).
func (r *SeedRetirementRepository) PausedBy(ctx context.Context, t domain.SourceType, baseURL string) (bool, error) {
	var n int64
	if err := r.db(ctx, true).Model(&SeedRetirement{}).
		Where("source_type = ? AND base_url = ? AND paused = ?", t, baseURL, true).Count(&n).Error; err != nil {
		return false, fmt.Errorf("seed retirements of %s %s: %w", t, baseURL, err)
	}
	return n > 0, nil
}
