package portfolio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
)

// Repository errors.
var (
	ErrNotFound    = errors.New("portfolio: not found")
	ErrPhotoLimit  = errors.New("portfolio: photo limit reached")
	ErrRateLimited = errors.New("portfolio: too many uploads, try again later")
	ErrUnknownItem = errors.New("portfolio: unknown photo")
	// ErrModerated means the seeker tried to add back something an admin
	// removed.
	ErrModerated = errors.New("portfolio: this was removed by a moderator and cannot be added again")
)

// Repository stores portfolio items.
type Repository interface {
	// List returns the live items of a profile in display order, read as
	// that profile (the owner).
	List(ctx context.Context, profileID string) ([]Item, error)
	// ListForService is List read in the service scope (the ATS view for an
	// employer the seeker applied to, admin review).
	ListForService(ctx context.Context, profileID string) ([]Item, error)
	// ReserveUpload records one upload attempt before the photo is decoded,
	// refusing it with ErrPhotoLimit or ErrRateLimited. Every attempt counts
	// toward the hourly limit, including ones that fail to decode or are
	// deleted later. It also purges the profile's removed (not moderated)
	// photos and attempts older than since.
	ReserveUpload(ctx context.Context, profileID string, maxPhotos, perHour int, since time.Time) error
	// CreatePhoto inserts a photo at the end, re-checking the photo limit
	// under a per-profile lock so concurrent uploads cannot exceed it.
	CreatePhoto(ctx context.Context, item *Item, maxPhotos int) error
	// GetPhoto returns a live photo by id.
	GetPhoto(ctx context.Context, id string) (*Item, error)
	// DeletePhoto soft-deletes the owner's photo and returns it.
	DeletePhoto(ctx context.Context, profileID, id string) (*Item, error)
	// ReplaceText sets photo captions and order and replaces work entries
	// and links, in one transaction.
	ReplaceText(ctx context.Context, profileID string, photos []PhotoInput, work []WorkInput, links []LinkInput) error
	// Moderate removes any live item by id (admin) and returns it.
	Moderate(ctx context.Context, id, note string, at time.Time) (*Item, error)
	// ListAll returns every item of a profile, removed ones included, read
	// as the owner (account deletion: which stored photos to delete).
	ListAll(ctx context.Context, profileID string) ([]Item, error)
	// Erase hard-deletes every item of a profile, removed ones included,
	// as the owner (account deletion) and returns how many went.
	Erase(ctx context.Context, profileID string) (int64, error)
}

// GormRepository implements Repository with gorm.
type GormRepository struct {
	DB func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewGormRepository builds the repository.
func NewGormRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *GormRepository {
	return &GormRepository{DB: db}
}

// Row-level security on candidate_portfolio_items (migration
// 20261203_0036_portfolio_rls.sql) admits a transaction only to the rows of
// the profile bound with set_config(portfolioOwnerSetting), or, for
// portfolioScopeSetting, every row read-only (service) or read+update
// (admin, moderation). Every query runs in such a transaction.
const (
	portfolioOwnerSetting = "stawi.portfolio_owner"
	portfolioScopeSetting = "stawi.portfolio_scope"
	scopeService          = "service"
	scopeAdmin            = "admin"
)

// asOwner runs fn in a transaction bound to profileID.
func (r *GormRepository) asOwner(ctx context.Context, profileID string, fn func(tx *gorm.DB) error) error {
	return r.DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT set_config('`+portfolioOwnerSetting+`', ?, true)`, profileID).Error; err != nil {
			return fmt.Errorf("portfolio: bind owner: %w", err)
		}
		return fn(tx)
	})
}

// asScope runs fn in a transaction with the service or admin scope.
func (r *GormRepository) asScope(ctx context.Context, scope string, fn func(tx *gorm.DB) error) error {
	return r.DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT set_config('`+portfolioScopeSetting+`', ?, true)`, scope).Error; err != nil {
			return fmt.Errorf("portfolio: bind scope: %w", err)
		}
		return fn(tx)
	})
}

var kindOrder = "CASE kind WHEN 'photo' THEN 0 WHEN 'work' THEN 1 ELSE 2 END"

func listProfile(tx *gorm.DB, profileID string) ([]Item, error) {
	var items []Item
	err := tx.Where("profile_id = ?", profileID).
		Order(kindOrder).Order("position").Order("created_at").Order("id").
		Find(&items).Error
	if err != nil {
		return nil, fmt.Errorf("portfolio: list: %w", err)
	}
	return items, nil
}

func (r *GormRepository) List(ctx context.Context, profileID string) (items []Item, err error) {
	err = r.asOwner(ctx, profileID, func(tx *gorm.DB) error {
		items, err = listProfile(tx, profileID)
		return err
	})
	return items, err
}

func (r *GormRepository) ListAll(ctx context.Context, profileID string) (items []Item, err error) {
	err = r.asOwner(ctx, profileID, func(tx *gorm.DB) error {
		if err := tx.Unscoped().Where("profile_id = ?", profileID).Order("created_at").Find(&items).Error; err != nil {
			return fmt.Errorf("portfolio: list all: %w", err)
		}
		return nil
	})
	return items, err
}

func (r *GormRepository) Erase(ctx context.Context, profileID string) (n int64, err error) {
	err = r.asOwner(ctx, profileID, func(tx *gorm.DB) error {
		res := tx.Unscoped().Where("profile_id = ?", profileID).Delete(&Item{})
		if res.Error != nil {
			return fmt.Errorf("portfolio: erase: %w", res.Error)
		}
		n = res.RowsAffected
		return nil
	})
	return n, err
}

func (r *GormRepository) ListForService(ctx context.Context, profileID string) (items []Item, err error) {
	err = r.asScope(ctx, scopeService, func(tx *gorm.DB) error {
		items, err = listProfile(tx, profileID)
		return err
	})
	return items, err
}

func checkPhotoLimit(tx *gorm.DB, profileID string, maxPhotos int) error {
	var live int64
	if err := tx.Model(&Item{}).Where("profile_id = ? AND kind = ?", profileID, KindPhoto).
		Count(&live).Error; err != nil {
		return fmt.Errorf("portfolio: count photos: %w", err)
	}
	if int(live) >= maxPhotos {
		return ErrPhotoLimit
	}
	return nil
}

func lockProfile(tx *gorm.DB, profileID string) error {
	if err := dataguard.Claim(tx, "candidate_portfolio_items:"+profileID); err != nil {
		return fmt.Errorf("portfolio: claim profile: %w", err)
	}
	return nil
}

func (r *GormRepository) ReserveUpload(ctx context.Context, profileID string, maxPhotos, perHour int, since time.Time) error {
	return r.asOwner(ctx, profileID, func(tx *gorm.DB) error {
		if err := lockProfile(tx, profileID); err != nil {
			return err
		}
		// Removed photos and attempts past the rate window carry nothing the
		// limits or moderation need (moderated rows stay as the record).
		if err := tx.Unscoped().
			Where("profile_id = ? AND kind IN ? AND deleted_at < ? AND moderated_at IS NULL",
				profileID, []string{KindPhoto, KindAttempt}, since).
			Delete(&Item{}).Error; err != nil {
			return fmt.Errorf("portfolio: purge: %w", err)
		}
		if err := checkPhotoLimit(tx, profileID, maxPhotos); err != nil {
			return err
		}
		if perHour > 0 {
			var recent int64
			if err := tx.Unscoped().Model(&Item{}).
				Where("profile_id = ? AND kind = ? AND created_at > ?", profileID, KindAttempt, since).
				Count(&recent).Error; err != nil {
				return fmt.Errorf("portfolio: count uploads: %w", err)
			}
			if int(recent) >= perHour {
				return ErrRateLimited
			}
		}
		// The attempt row is born deleted: it only counts, it never shows.
		attempt := Item{ProfileID: profileID, Kind: KindAttempt}
		attempt.DeletedAt = gorm.DeletedAt{Time: time.Now().UTC(), Valid: true}
		if err := tx.Create(&attempt).Error; err != nil {
			return fmt.Errorf("portfolio: record upload: %w", err)
		}
		return nil
	})
}

// wasModerated reports whether an admin removed an item of the profile
// matching the condition.
func wasModerated(tx *gorm.DB, profileID, kind, cond string, args ...any) (bool, error) {
	var n int64
	q := tx.Unscoped().Model(&Item{}).
		Where("profile_id = ? AND kind = ? AND moderated_at IS NOT NULL", profileID, kind).
		Where(cond, args...)
	if err := q.Count(&n).Error; err != nil {
		return false, fmt.Errorf("portfolio: moderation check: %w", err)
	}
	return n > 0, nil
}

func (r *GormRepository) CreatePhoto(ctx context.Context, item *Item, maxPhotos int) error {
	return r.asOwner(ctx, item.ProfileID, func(tx *gorm.DB) error {
		if err := lockProfile(tx, item.ProfileID); err != nil {
			return err
		}
		if err := checkPhotoLimit(tx, item.ProfileID, maxPhotos); err != nil {
			return err
		}
		// Re-encoding is deterministic, so the same photo has the same hash.
		if item.ContentHash != "" {
			removed, err := wasModerated(tx, item.ProfileID, KindPhoto, "content_hash = ?", item.ContentHash)
			if err != nil {
				return err
			}
			if removed {
				return ErrModerated
			}
		}
		var next int
		if err := tx.Model(&Item{}).Where("profile_id = ? AND kind = ?", item.ProfileID, KindPhoto).
			Select("COALESCE(MAX(position), -1) + 1").Scan(&next).Error; err != nil {
			return fmt.Errorf("portfolio: next position: %w", err)
		}
		item.Kind = KindPhoto
		item.Position = next
		if err := tx.Create(item).Error; err != nil {
			return fmt.Errorf("portfolio: create photo: %w", err)
		}
		return nil
	})
}

// GetPhoto reads in the service scope: the photo route serves whoever
// holds a valid signed URL, and the signature was checked before.
func (r *GormRepository) GetPhoto(ctx context.Context, id string) (*Item, error) {
	var it Item
	err := r.asScope(ctx, scopeService, func(tx *gorm.DB) error {
		return tx.Where("id = ? AND kind = ?", id, KindPhoto).Take(&it).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("portfolio: get photo: %w", err)
	}
	return &it, nil
}

func (r *GormRepository) DeletePhoto(ctx context.Context, profileID, id string) (*Item, error) {
	var it Item
	err := r.asOwner(ctx, profileID, func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND profile_id = ? AND kind = ?", id, profileID, KindPhoto).Take(&it).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("portfolio: find photo: %w", err)
		}
		if err := tx.Delete(&it).Error; err != nil {
			return fmt.Errorf("portfolio: delete photo: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (r *GormRepository) ReplaceText(ctx context.Context, profileID string, photos []PhotoInput, work []WorkInput, links []LinkInput) error {
	return r.asOwner(ctx, profileID, func(tx *gorm.DB) error {
		if err := lockProfile(tx, profileID); err != nil {
			return err
		}
		for _, l := range links {
			removed, err := wasModerated(tx, profileID, KindLink, "url = ?", l.URL)
			if err != nil {
				return err
			}
			if removed {
				return ErrModerated
			}
		}
		for _, w := range work {
			removed, err := wasModerated(tx, profileID, KindWork, "title = ? AND description = ?", w.Title, w.Description)
			if err != nil {
				return err
			}
			if removed {
				return ErrModerated
			}
		}
		var existing []Item
		if err := tx.Where("profile_id = ? AND kind = ?", profileID, KindPhoto).
			Order("position").Order("created_at").Find(&existing).Error; err != nil {
			return fmt.Errorf("portfolio: load photos: %w", err)
		}
		byID := make(map[string]*Item, len(existing))
		for i := range existing {
			byID[existing[i].ID] = &existing[i]
		}
		pos := 0
		listed := map[string]bool{}
		for _, p := range photos {
			it, ok := byID[p.ID]
			if !ok {
				return ErrUnknownItem
			}
			if listed[p.ID] {
				continue
			}
			listed[p.ID] = true
			if err := tx.Model(&Item{}).Where("id = ?", it.ID).
				Updates(map[string]any{"caption": p.Caption, "position": pos}).Error; err != nil {
				return fmt.Errorf("portfolio: update photo: %w", err)
			}
			pos++
		}
		// Photos not listed keep their order after the listed ones.
		for _, it := range existing {
			if listed[it.ID] {
				continue
			}
			if err := tx.Model(&Item{}).Where("id = ?", it.ID).Update("position", pos).Error; err != nil {
				return fmt.Errorf("portfolio: reorder photo: %w", err)
			}
			pos++
		}
		// Work entries and links are plain text the seeker replaces as a
		// whole: hard delete, so old text does not linger in the table.
		if err := tx.Unscoped().Where("profile_id = ? AND kind IN ? AND moderated_at IS NULL", profileID,
			[]string{KindWork, KindLink}).Delete(&Item{}).Error; err != nil {
			return fmt.Errorf("portfolio: clear text: %w", err)
		}
		rows := make([]Item, 0, len(work)+len(links))
		for i, w := range work {
			rows = append(rows, Item{ProfileID: profileID, Kind: KindWork, Position: i,
				Title: w.Title, Place: w.Where, Period: w.When, Description: w.Description})
		}
		for i, l := range links {
			rows = append(rows, Item{ProfileID: profileID, Kind: KindLink, Position: i, URL: l.URL, Label: l.Label})
		}
		if len(rows) > 0 {
			if err := tx.Create(&rows).Error; err != nil {
				return fmt.Errorf("portfolio: save text: %w", err)
			}
		}
		return nil
	})
}

func (r *GormRepository) Moderate(ctx context.Context, id, note string, at time.Time) (*Item, error) {
	var it Item
	err := r.asScope(ctx, scopeAdmin, func(tx *gorm.DB) error {
		if err := tx.Where("id = ?", id).Take(&it).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("portfolio: find item: %w", err)
		}
		if err := tx.Model(&Item{}).Where("id = ?", id).
			Updates(map[string]any{"moderated_at": at, "moderation_note": note}).Error; err != nil {
			return fmt.Errorf("portfolio: mark moderated: %w", err)
		}
		if err := tx.Delete(&Item{}, "id = ?", id).Error; err != nil {
			return fmt.Errorf("portfolio: remove item: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &it, nil
}
