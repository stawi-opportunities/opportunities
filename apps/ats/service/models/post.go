package models

import (
	"time"

	"github.com/pitabwire/frame/v3/data"
)

// Post is a job post by a household or small business: the post side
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
	// closes the job then): the free or paid end time. While the post
	// waits for its first payment it is the length bought, from now.
	ExpiresAt time.Time `gorm:"not null;index:ats_posts_open_expiry,where:closed_reason = ''" json:"expires_at"`
	// ClosedReason is "" while the post runs; closed, expired or refunded
	// after it ran; unpaid while it waits for its first payment.
	ClosedReason string `gorm:"type:varchar(20);not null;default:''" json:"closed_reason"`
	// Free marks the poster's one free post.
	Free bool `gorm:"not null;default:false" json:"free"`
	// PendingPromptID is the checkout (billing prompt id) the post waits
	// on: its first payment, or more days. The paid checkout's post is
	// applied here; "" when nothing is being bought for it.
	PendingPromptID string `gorm:"type:varchar(64);not null;default:'';index:ats_posts_pending_prompt,where:pending_prompt_id <> ''" json:"-"`
	// PendingSince is when the current PendingPromptID checkout was
	// opened: a post awaiting its first payment is purged that long after
	// its latest checkout, not after it was made.
	PendingSince *time.Time `json:"-"`
	// ReminderFor is the expiry the "your post ends soon" message was
	// sent for (another one goes out when more days move the expiry).
	ReminderFor *time.Time `json:"-"`
	ClosedAt    *time.Time
	// HoldReason is the content check's verdict on the current text
	// (crawlaccept.HoldReason: scam or discriminatory), "" when it passed.
	HoldReason string `gorm:"type:varchar(20);not null;default:''" json:"hold_reason"`
	Renewals   int    `gorm:"not null;default:0" json:"renewals"`
	// Runs counts the times the post went back up after being off the
	// board (0: its first run). A credit records the run it was spent on,
	// so a refund never touches a later, separately paid run.
	Runs int `gorm:"not null;default:0" json:"-"`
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
	// PostUnpaid: the post waits for its first payment (never listed yet).
	PostUnpaid = "unpaid"
	// PostRefunded: the payment that put the post up was refunded.
	PostRefunded = "refunded"
)

// PostCredit is one post's worth of a paid posting product: a checkout for
// a payment for five 14-day posts (post_14d_x5) grants five credits of 14 days; one post of 3 months (post_90d) one credit of 90. A credit is
// used by putting a post up for its days or adding its days to a post, and
// withdrawn (RevokedAt) when the checkout is refunded. Credits live in the
// poster's personal workspace partition, with their posts.
type PostCredit struct {
	data.BaseModel `gorm:"embedded"`

	PosterProfileID string `gorm:"type:varchar(50);not null;index:ats_post_credits_free,priority:1,where:post_id = '' AND revoked_at IS NULL" json:"poster_profile_id"`
	// PromptID is the checkout that bought it; Seq numbers its credits.
	PromptID  string `gorm:"type:varchar(64);not null;uniqueIndex:ats_post_credits_prompt_seq,priority:1" json:"prompt_id"`
	Seq       int    `gorm:"not null;uniqueIndex:ats_post_credits_prompt_seq,priority:2" json:"seq"`
	ProductID string `gorm:"type:varchar(40);not null" json:"product_id"`
	Days      int    `gorm:"not null;index:ats_post_credits_free,priority:2,where:post_id = '' AND revoked_at IS NULL" json:"days"`
	// PostID is the post (job id) that used it, "" while unused.
	PostID string     `gorm:"type:varchar(50);not null;default:'';index" json:"post_id"`
	UsedAt *time.Time `json:"used_at,omitempty"`
	// Effect is what spending it did to the post: put it up (CreditPutUp)
	// or added its days to the running post's end (CreditExtended). A
	// refund undoes exactly that.
	Effect string `gorm:"type:varchar(10);not null;default:''" json:"effect"`
	// Run is the post's run (Post.Runs) the credit was spent on.
	Run       int        `gorm:"not null;default:0" json:"run"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// What spending a post credit did (PostCredit.Effect).
const (
	CreditPutUp    = "up"
	CreditExtended = "extend"
)

func (PostCredit) TableName() string { return "ats_post_credits" }

// PostFreeClaim records that a poster identity used its one free post. A
// poster is known by their profile and by each verified email, phone and
// contact they had when posting (KeyHash: SHA-256 of "kind:value", so no
// address is stored); a key already claimed means no free post, whichever
// account it is used from.
type PostFreeClaim struct {
	data.BaseModel `gorm:"embedded"`

	KeyHash         string `gorm:"type:varchar(64);not null;uniqueIndex" json:"-"`
	PosterProfileID string `gorm:"type:varchar(50);not null;index" json:"poster_profile_id"`
	PostID          string `gorm:"type:varchar(50);not null" json:"post_id"`
}

func (PostFreeClaim) TableName() string { return "ats_post_free_claims" }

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
