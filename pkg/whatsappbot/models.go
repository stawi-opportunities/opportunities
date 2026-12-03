// Package whatsappbot is the Stawi CV WhatsApp assistant: a small menu
// conversation (search jobs, my matches, post a job, alerts, help) in
// English and Swahili, run over the messages service-notification
// receives on the Stawi CV WhatsApp number.
//
// People are addressed by their profile-service contact id. The
// assistant never sees, stores or logs a phone number or message text:
// service-notification's WhatsApp integration resolves the sender's
// number to a contact before the message reaches the rx queue, and
// replies go back to that contact id.
//
// Design: docs/superpowers/specs/2026-12-03-whatsapp-assistant-design.md.
package whatsappbot

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// SessionRecord is one sender's conversation, keyed by contact id. It
// holds only conversation state (language, flow, step, answers, the
// search cursor) and the rate window.
type SessionRecord struct {
	ContactID string `gorm:"primaryKey;type:varchar(64)"`
	// State is the encoded State.
	State json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	// ExpiresAt ends the conversation (idle timeout); a later message
	// starts again at the menu (language kept).
	ExpiresAt time.Time `gorm:"not null;index"`
	// WindowStart / WindowCount count messages in the short rate window;
	// DayStart / DayCount in the current day.
	WindowStart time.Time `gorm:"not null"`
	WindowCount int       `gorm:"not null;default:0"`
	DayStart    time.Time `gorm:"not null"`
	DayCount    int       `gorm:"not null;default:0"`
	// Throttled is set once the "slow down" reply went out for the
	// current window, so it is sent once.
	Throttled  bool      `gorm:"not null;default:false"`
	CreatedAt  time.Time `gorm:"not null;default:now()"`
	ModifiedAt time.Time `gorm:"not null;default:now()"`
}

// TableName is the sessions table.
func (SessionRecord) TableName() string { return "whatsapp_sessions" }

// InboundRecord marks a message handled: Meta and the queue redeliver,
// and a message is answered once. Rows are dropped after a week.
type InboundRecord struct {
	MessageID string    `gorm:"primaryKey;type:varchar(64)"`
	CreatedAt time.Time `gorm:"not null;default:now();index"`
}

// TableName is the handled-messages table.
func (InboundRecord) TableName() string { return "whatsapp_inbound_messages" }

// AlertOutboxRecord is one day's WhatsApp match alert for a candidate:
// every match alert of the day is summed into it, and it is sent once,
// outside quiet hours. Delivery uses pkg/leasedoutbox.
type AlertOutboxRecord struct {
	ID          string `gorm:"primaryKey;type:varchar(20)"`
	CandidateID string `gorm:"type:text;not null;index"`
	ProfileID   string `gorm:"type:text;not null"`
	// DedupeKey is candidate|local date: one message a day.
	DedupeKey     string `gorm:"type:text;not null;uniqueIndex"`
	Count         int    `gorm:"not null;default:0"`
	Language      string `gorm:"type:varchar(8);not null;default:'en'"`
	Status        string `gorm:"type:varchar(20);not null;default:pending;index:whatsapp_alert_outbox_due_idx,priority:1"`
	Attempts      int    `gorm:"not null;default:0"`
	ClaimToken    string `gorm:"type:varchar(40);not null;default:''"`
	LeaseUntil    *time.Time
	NextAttemptAt *time.Time     `gorm:"index:whatsapp_alert_outbox_due_idx,priority:2"`
	CreatedAt     time.Time      `gorm:"not null;default:now()"`
	ModifiedAt    time.Time      `gorm:"not null;default:now()"`
	Version       int            `gorm:"not null;default:0"`
	DeletedAt     gorm.DeletedAt `gorm:"index"`
}

// TableName is the WhatsApp alert outbox.
func (AlertOutboxRecord) TableName() string { return "whatsapp_alert_outbox" }

// Schema lists the tables the matching setup Job AutoMigrates.
func Schema() []any {
	return []any{&SessionRecord{}, &InboundRecord{}, &AlertOutboxRecord{}}
}
