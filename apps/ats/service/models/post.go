package models

import (
	"time"

	"github.com/pitabwire/frame/v3/data"
)

// Post is a free job post by a household or small business: the post side
// of its Job (origin "post"), which carries the title, description, town,
// status and listing state. Both live in the poster's personal workspace
// partition (models.WorkspaceKindPersonal), so applications, interviews and
// the Hire screens work on posts as on any job.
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
	StartDate *time.Time `gorm:"type:date" json:"start_date,omitempty"`
	// ContactPhone and ContactMethod are no longer used (seekers apply in
	// the site; no number is collected). Kept as nullable columns so the
	// running schema needs no destructive change; drop them in a later
	// migration (docs/ops/ats-runbook.md).
	ContactPhone  *string `gorm:"type:varchar(20)" json:"-"`
	ContactMethod *string `gorm:"type:varchar(10)" json:"-"`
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

// PostDraft is a job post sent as a WhatsApp or SMS message, waiting for
// the sender to confirm it on the site: the message's fields, the number
// it came from (only a poster signed in with that number may open it) and
// the hash of the one-time link token.
type PostDraft struct {
	data.BaseModel `gorm:"embedded"`

	TokenHash string `gorm:"type:varchar(64);not null;uniqueIndex" json:"-"`
	// SourceMessageID is the inbound message's id (service-notification):
	// a redelivered message makes no second draft.
	SourceMessageID string `gorm:"type:varchar(64);not null;uniqueIndex" json:"source_message_id"`
	// Phone is the sender's number (SMS senders the gateway gave as a
	// number), or empty when the sender came as a profile-service contact.
	Phone string `gorm:"type:varchar(20);not null;default:'';index" json:"phone"`
	// ContactID is the sender's profile-service contact (WhatsApp, and SMS
	// once service-notification resolves senders to contacts): only a poster
	// signed in with that contact may open the draft.
	ContactID string `gorm:"type:varchar(64);not null;default:'';index" json:"contact_id"`
	Channel   string `gorm:"type:varchar(16);not null" json:"channel"`
	Lang      string `gorm:"type:varchar(8);not null;default:'en'" json:"lang"`
	// DraftJSON is the parsed post (postintake.Draft).
	DraftJSON string     `gorm:"type:text;not null" json:"draft_json"`
	ExpiresAt time.Time  `gorm:"not null;index" json:"expires_at"`
	ClaimedBy string     `gorm:"type:varchar(50);not null;default:''" json:"claimed_by"`
	ClaimedAt *time.Time `json:"claimed_at,omitempty"`
}

func (PostDraft) TableName() string { return "ats_post_drafts" }
