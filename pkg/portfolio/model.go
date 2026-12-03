// Package portfolio is a seeker's "My work": photos of things they made or
// did, past work entries and links to their work. Photos are private: they
// are served only through short-lived signed URLs handed to the owner and to
// employers the seeker applied to (see docs/superpowers/specs/
// 2026-12-03-seeker-portfolio-design.md).
package portfolio

import (
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Item kinds.
const (
	KindPhoto = "photo"
	KindWork  = "work"
	KindLink  = "link"
	// KindAttempt records one photo upload attempt for the hourly limit. It
	// is stored already soft-deleted, so it never shows.
	KindAttempt = "attempt"
)

// Item is one photo, work entry or link of a seeker's portfolio.
type Item struct {
	domain.BaseModel
	// ProfileID is the platform profile id (JWT sub); the ATS application
	// carries the same id.
	ProfileID string `gorm:"type:varchar(50);not null;index:candidate_portfolio_items_owner_idx,priority:1"`
	Kind      string `gorm:"type:varchar(10);not null;index:candidate_portfolio_items_owner_idx,priority:2"`
	Position  int    `gorm:"not null;default:0;index:candidate_portfolio_items_owner_idx,priority:3"`

	// Photo.
	Caption     string `gorm:"type:text;not null;default:''"`
	ObjectKey   string `gorm:"type:text;not null;default:''"`
	ThumbKey    string `gorm:"type:text;not null;default:''"`
	Width       int    `gorm:"not null;default:0"`
	Height      int    `gorm:"not null;default:0"`
	SizeBytes   int64  `gorm:"not null;default:0"`
	ContentHash string `gorm:"type:varchar(64);not null;default:''"`

	// Work entry.
	Title       string `gorm:"type:text;not null;default:''"`
	Place       string `gorm:"type:text;not null;default:''"`
	Period      string `gorm:"type:text;not null;default:''"`
	Description string `gorm:"type:text;not null;default:''"`

	// Link.
	URL   string `gorm:"type:text;not null;default:''"`
	Label string `gorm:"type:text;not null;default:''"`

	// ModeratedAt is set when an admin removed the item (with DeletedAt).
	ModeratedAt    *time.Time
	ModerationNote string `gorm:"type:text;not null;default:''"`
}

func (Item) TableName() string { return "candidate_portfolio_items" }

// Schema returns the tables this package owns, for AutoMigrate.
func Schema() []any { return []any{&Item{}} }
