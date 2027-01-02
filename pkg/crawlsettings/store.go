package crawlsettings

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Setting is one admin override. A key with no row resolves to its env var
// or default.
type Setting struct {
	domain.BaseModel
	Key   string `gorm:"type:varchar(96);not null;uniqueIndex:idx_crawl_settings_key" json:"key"`
	Value string `gorm:"type:text;not null" json:"value"`
	// Version increments on every write; Set compares it to refuse a write
	// based on a stale read (two operators editing at once).
	Version   int    `gorm:"not null;default:1" json:"version"`
	UpdatedBy string `gorm:"type:varchar(64);not null;default:''" json:"updated_by"`
	// Cleared marks a reset: the row stays (as a tombstone) so the version
	// only ever goes up, and a writer holding a version from before the
	// reset gets a conflict instead of overwriting a newer value.
	Cleared bool `gorm:"not null;default:false" json:"cleared"`
}

// active reports whether the row is an override (not a reset tombstone).
func (s Setting) active() bool { return !s.Cleared }

// TableName is the overrides table (crawl database).
func (Setting) TableName() string { return "crawl_settings" }

// ErrVersionConflict: the setting changed since the caller read it.
var ErrVersionConflict = errors.New("crawlsettings: setting changed since it was read; reload and retry")

// Repository reads and writes overrides. Every write commits its audit row in
// the same transaction.
type Repository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewRepository builds the repository over the crawl database.
func NewRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *Repository {
	return &Repository{db: db}
}

// isUniqueViolation reports a PostgreSQL unique_violation (23505).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// All returns every row, reset tombstones included.
func (r *Repository) All(ctx context.Context) ([]Setting, error) {
	var rows []Setting
	if err := r.db(ctx, true).Order("key").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("crawlsettings: list: %w", err)
	}
	return rows, nil
}

// write is one override change; remove deletes the row.
type write struct {
	key             string
	value           string
	remove          bool
	expectedVersion int
	actor           string
}

// apply runs w in one transaction: it reads the current row, checks the
// version, writes or deletes the override and inserts the audit entry (whose
// Before/After the caller filled from the read row via build). Concurrent
// writers are serialised by the row version compare-and-set and the unique
// key on first insert, not a database lock.
func (r *Repository) apply(ctx context.Context, w write, build func(prev *Setting) (*adminaudit.Entry, error)) (*Setting, error) {
	var out *Setting
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		var prev Setting
		res := tx.Where("key = ?", w.key).Limit(1).Find(&prev)
		if res.Error != nil {
			return fmt.Errorf("crawlsettings: load %s: %w", w.key, res.Error)
		}
		var prevPtr *Setting
		current := 0
		if res.RowsAffected == 1 {
			prevPtr = &prev
			current = prev.Version
		}
		if w.expectedVersion >= 0 && w.expectedVersion != current {
			return ErrVersionConflict
		}
		entry, err := build(prevPtr)
		if err != nil {
			return err
		}
		switch {
		case prevPtr == nil && w.remove:
			// Nothing to reset; the audit row still records the request.
		case prevPtr == nil:
			row := Setting{Key: w.key, Value: w.value, Version: 1, UpdatedBy: w.actor}
			if err := tx.Create(&row).Error; err != nil {
				if isUniqueViolation(err) {
					// A concurrent first write won the insert.
					return ErrVersionConflict
				}
				return fmt.Errorf("crawlsettings: insert %s: %w", w.key, err)
			}
			out = &row
		default:
			currentVersion := prev.Version
			prev.Version, prev.UpdatedBy, prev.Cleared = prev.Version+1, w.actor, w.remove
			if w.remove {
				prev.Value = ""
			} else {
				prev.Value = w.value
			}
			res := tx.Model(&Setting{}).
				Where("id = ? AND version = ?", prev.ID, currentVersion).
				Updates(map[string]any{
					"value": prev.Value, "version": prev.Version, "updated_by": prev.UpdatedBy,
					"cleared": prev.Cleared, "updated_at": gorm.Expr("now()"),
				})
			if res.Error != nil {
				return fmt.Errorf("crawlsettings: update %s: %w", w.key, res.Error)
			}
			if res.RowsAffected == 0 {
				// A concurrent writer changed the row since our read.
				return ErrVersionConflict
			}
			out = &prev
		}
		return adminaudit.RecordTx(tx, entry)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
