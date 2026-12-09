package candidatestore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CVFix is one "do this first" improvement for a candidate's CV, as the
// cv-improve stage produced it (eventsv1.CVFix).
type CVFix struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Impact   string `json:"impact,omitempty"`
	Category string `json:"category,omitempty"`
	Why      string `json:"why,omitempty"`
	// Rewrite is a suggested replacement text; empty when none was made.
	Rewrite string `json:"rewrite,omitempty"`
	// Suggestions are concrete words or phrases to add.
	Suggestions []string `json:"suggestions,omitempty"`
}

// CVFixesRecord holds the latest CV fixes of one candidate (keyed by the
// platform profile id the CV pipeline uses). One row per candidate; a
// newer CV version replaces it.
type CVFixesRecord struct {
	domain.BaseModel
	CandidateID string `gorm:"type:text;not null;uniqueIndex:candidate_cv_fixes_candidate_uidx"`
	CVVersion   int    `gorm:"not null;default:0"`
	// FixCount is len(Fixes), so the upsert can compare without reading JSON.
	FixCount     int     `gorm:"not null;default:0"`
	Fixes        []CVFix `gorm:"type:jsonb;not null;default:'[]';serializer:json"`
	ModelVersion string  `gorm:"type:text;not null;default:''"`
}

func (CVFixesRecord) TableName() string { return "candidate_cv_fixes" }

// CVFixesRepository stores each candidate's latest CV fixes.
type CVFixesRepository interface {
	// Save stores fixes for cvVersion unless the row already holds a newer
	// version, or the same version with fixes while these are empty (an
	// outage in the fix generator emits an empty list). It reports whether
	// the row was written. Redelivery is idempotent.
	Save(ctx context.Context, candidateID string, cvVersion int, fixes []CVFix, modelVersion string) (bool, error)
	// Latest returns the candidate's stored fixes, or nil when there are none.
	Latest(ctx context.Context, candidateID string) (*CVFixesRecord, error)
}

type cvFixesRepository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewCVFixesRepository wires the repository on Frame's datastore pool.
func NewCVFixesRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) CVFixesRepository {
	return &cvFixesRepository{db: db}
}

func (r *cvFixesRepository) Save(ctx context.Context, candidateID string, cvVersion int, fixes []CVFix, modelVersion string) (bool, error) {
	if candidateID == "" {
		return false, errors.New("candidatestore: save cv fixes: candidate id is required")
	}
	if fixes == nil {
		fixes = []CVFix{}
	}
	rec := &CVFixesRecord{
		CandidateID:  candidateID,
		CVVersion:    cvVersion,
		FixCount:     len(fixes),
		Fixes:        fixes,
		ModelVersion: modelVersion,
	}
	rec.UpdatedAt = time.Now().UTC()
	res := r.db(ctx, false).WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "candidate_id"}},
		// deleted_at too: a soft-deleted row (account erasure) comes back
		// live with the new fixes instead of staying hidden.
		DoUpdates: clause.AssignmentColumns([]string{"cv_version", "fix_count", "fixes", "model_version", "updated_at", "deleted_at"}),
		Where: clause.Where{Exprs: []clause.Expression{clause.Expr{
			SQL: "candidate_cv_fixes.deleted_at IS NOT NULL OR " +
				"candidate_cv_fixes.cv_version < excluded.cv_version OR " +
				"(candidate_cv_fixes.cv_version = excluded.cv_version AND " +
				"(excluded.fix_count > 0 OR candidate_cv_fixes.fix_count = 0))",
		}}},
	}).Create(rec)
	if res.Error != nil {
		return false, fmt.Errorf("candidatestore: save cv fixes: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (r *cvFixesRepository) Latest(ctx context.Context, candidateID string) (*CVFixesRecord, error) {
	var rec CVFixesRecord
	err := r.db(ctx, true).WithContext(ctx).Where("candidate_id = ?", candidateID).Take(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("candidatestore: read cv fixes: %w", err)
	}
	if rec.Fixes == nil {
		rec.Fixes = []CVFix{}
	}
	return &rec, nil
}
