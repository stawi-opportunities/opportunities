package models

import (
	"time"

	"github.com/pitabwire/frame/v3/data"
)

// Post is a free job post by a household or small business: the post side
// of its Job (origin "post"), which carries the title, description, town,
// status and listing state. Posts live in the Stawi CV partition (the
// workspace registry partition) and belong to PosterProfileID alone.
type Post struct {
	data.BaseModel `gorm:"embedded"`

	JobID           string `gorm:"type:varchar(50);not null;uniqueIndex" json:"job_id"`
	PosterProfileID string `gorm:"type:varchar(50);not null;index:ats_posts_poster,priority:1" json:"poster_profile_id"`
	Occupation      string `gorm:"type:varchar(80);not null;default:''" json:"occupation"`
	Country         string `gorm:"type:varchar(2);not null;default:''" json:"country"`
	PayMin          int64  `gorm:"not null;default:0" json:"pay_min"`
	PayMax          int64  `gorm:"not null;default:0" json:"pay_max"`
	PayCurrency     string `gorm:"type:varchar(3);not null;default:''" json:"pay_currency"`
	PayPeriod       string `gorm:"type:varchar(10);not null;default:''" json:"pay_period"`
	EmploymentType  string `gorm:"type:varchar(20);not null;default:''" json:"employment_type"`
	// StartDate is the day work starts (nil: as soon as possible).
	StartDate     *time.Time `gorm:"type:date" json:"start_date,omitempty"`
	ContactPhone  string     `gorm:"type:varchar(20);not null" json:"contact_phone"`
	ContactMethod string     `gorm:"type:varchar(10);not null" json:"contact_method"`
	// ExpiresAt is when the listing comes off the board (the expiry sweep
	// closes the job then).
	ExpiresAt time.Time `gorm:"not null;index:ats_posts_open_expiry,where:closed_reason = ''" json:"expires_at"`
	// ClosedReason is "" while the post runs, closed or expired after.
	ClosedReason string `gorm:"type:varchar(20);not null;default:''" json:"closed_reason"`
	ClosedAt     *time.Time
	// HoldReason is the scam check's verdict on the current text
	// (crawlaccept.HoldReason), "" when it passed.
	HoldReason string `gorm:"type:varchar(20);not null;default:''" json:"hold_reason"`
	Renewals   int    `gorm:"not null;default:0" json:"renewals"`
	// EditWindowStart and EditsInWindow count the poster's edits in the
	// current 24 hours (each edit republishes the listing).
	EditWindowStart *time.Time `json:"-"`
	EditsInWindow   int        `gorm:"not null;default:0" json:"-"`
}

func (Post) TableName() string { return "ats_posts" }

// Post closed reasons.
const (
	PostClosedByPoster = "closed"
	PostExpired        = "expired"
)
