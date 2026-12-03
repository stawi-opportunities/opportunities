package portfolio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Repository errors.
var (
	ErrNotFound    = errors.New("portfolio: not found")
	ErrPhotoLimit  = errors.New("portfolio: photo limit reached")
	ErrRateLimited = errors.New("portfolio: too many uploads, try again later")
	ErrUnknownItem = errors.New("portfolio: unknown photo")
)

// Repository stores portfolio items.
type Repository interface {
	// List returns the live items of a profile in display order.
	List(ctx context.Context, profileID string) ([]Item, error)
	// CheckUpload reports ErrPhotoLimit / ErrRateLimited without writing.
	CheckUpload(ctx context.Context, profileID string, maxPhotos, perHour int, since time.Time) error
	// CreatePhoto inserts a photo at the end, re-checking both limits under
	// a per-profile lock so concurrent uploads cannot exceed them.
	CreatePhoto(ctx context.Context, item *Item, maxPhotos, perHour int, since time.Time) error
	// GetPhoto returns a live photo by id.
	GetPhoto(ctx context.Context, id string) (*Item, error)
	// DeletePhoto soft-deletes the owner's photo and returns it.
	DeletePhoto(ctx context.Context, profileID, id string) (*Item, error)
	// ReplaceText sets photo captions and order and replaces work entries
	// and links, in one transaction.
	ReplaceText(ctx context.Context, profileID string, photos []PhotoInput, work []WorkInput, links []LinkInput) error
	// Moderate removes any live item by id (admin) and returns it.
	Moderate(ctx context.Context, id, note string, at time.Time) (*Item, error)
}

// GormRepository implements Repository with gorm.
type GormRepository struct {
	DB func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewGormRepository builds the repository.
func NewGormRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *GormRepository {
	return &GormRepository{DB: db}
}

var kindOrder = "CASE kind WHEN 'photo' THEN 0 WHEN 'work' THEN 1 ELSE 2 END"

func (r *GormRepository) List(ctx context.Context, profileID string) ([]Item, error) {
	var items []Item
	err := r.DB(ctx, true).
		Where("profile_id = ?", profileID).
		Order(kindOrder).Order("position").Order("created_at").Order("id").
		Find(&items).Error
	if err != nil {
		return nil, fmt.Errorf("portfolio: list: %w", err)
	}
	return items, nil
}

func checkLimits(tx *gorm.DB, profileID string, maxPhotos, perHour int, since time.Time) error {
	var live int64
	if err := tx.Model(&Item{}).Where("profile_id = ? AND kind = ?", profileID, KindPhoto).
		Count(&live).Error; err != nil {
		return fmt.Errorf("portfolio: count photos: %w", err)
	}
	if int(live) >= maxPhotos {
		return ErrPhotoLimit
	}
	if perHour > 0 {
		var recent int64
		// Deleted photos count too, so delete-and-reupload cannot dodge it.
		if err := tx.Unscoped().Model(&Item{}).
			Where("profile_id = ? AND kind = ? AND created_at > ?", profileID, KindPhoto, since).
			Count(&recent).Error; err != nil {
			return fmt.Errorf("portfolio: count uploads: %w", err)
		}
		if int(recent) >= perHour {
			return ErrRateLimited
		}
	}
	return nil
}

func lockProfile(tx *gorm.DB, profileID string) error {
	if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('candidate_portfolio_items:' || ?::text, 0))`, profileID).Error; err != nil {
		return fmt.Errorf("portfolio: lock: %w", err)
	}
	return nil
}

func (r *GormRepository) CheckUpload(ctx context.Context, profileID string, maxPhotos, perHour int, since time.Time) error {
	return checkLimits(r.DB(ctx, true), profileID, maxPhotos, perHour, since)
}

func (r *GormRepository) CreatePhoto(ctx context.Context, item *Item, maxPhotos, perHour int, since time.Time) error {
	return r.DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := lockProfile(tx, item.ProfileID); err != nil {
			return err
		}
		if err := checkLimits(tx, item.ProfileID, maxPhotos, perHour, since); err != nil {
			return err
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

func (r *GormRepository) GetPhoto(ctx context.Context, id string) (*Item, error) {
	var it Item
	err := r.DB(ctx, true).Where("id = ? AND kind = ?", id, KindPhoto).Take(&it).Error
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
	err := r.DB(ctx, false).Transaction(func(tx *gorm.DB) error {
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
	return r.DB(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := lockProfile(tx, profileID); err != nil {
			return err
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
	err := r.DB(ctx, false).Transaction(func(tx *gorm.DB) error {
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
