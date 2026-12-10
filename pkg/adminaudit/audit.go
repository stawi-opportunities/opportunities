// Package adminaudit records every change an operator makes through the admin
// surface: who (the verified JWT profile), when, what (action and resource)
// and the value before and after the change.
//
// The log lives in the crawl database next to the crawl-plane tables it
// describes, so a crawl-setting change and its audit row commit in one
// transaction (crawlsettings.Repository.Set). Like the rest of the crawl
// plane it is not tenanted.
package adminaudit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Entry is one audited admin change. The log is append-only, so the model
// deliberately does not embed domain.BaseModel: no UpdatedAt, and no
// DeletedAt (a soft delete would be a delete). A trigger on the table
// refuses UPDATE, DELETE and TRUNCATE (crawler capability SQL
// 20261201_0027_admin_audit_append_only.sql).
type Entry struct {
	ID        string    `gorm:"type:varchar(20);primaryKey" json:"id"`
	CreatedAt time.Time `gorm:"not null;default:now();index:idx_admin_audit_created" json:"created_at"`
	// ActorID is the operator's profile id from the verified JWT.
	ActorID string `gorm:"type:varchar(64);not null;index:idx_admin_audit_actor,priority:1" json:"actor_id"`
	// Action is a verb such as "setting.update", "source.pause".
	Action string `gorm:"type:varchar(64);not null" json:"action"`
	// ResourceType ("setting", "source", "recipe", "catalog_command",
	// "matches", "how_to_apply") and ResourceID name what changed.
	ResourceType string `gorm:"type:varchar(32);not null;index:idx_admin_audit_resource,priority:1" json:"resource_type"`
	ResourceID   string `gorm:"type:varchar(128);not null;default:'';index:idx_admin_audit_resource,priority:2" json:"resource_id"`
	// Before and After are the JSON values around the change (null when the
	// resource did not exist before, or no longer exists after).
	Before json.RawMessage `gorm:"type:jsonb" json:"before,omitempty"`
	After  json.RawMessage `gorm:"type:jsonb" json:"after,omitempty"`
	// Reason is the operator's note, when given.
	Reason string `gorm:"type:text;not null;default:''" json:"reason"`
	// Phase is "" for a change recorded in the same transaction as the
	// change itself. A change applied to another store (catalog database,
	// R2, matching) is recorded twice: "intent" before it is attempted (the
	// attempt is refused when that row cannot be written) and "outcome"
	// after.
	Phase string `gorm:"type:varchar(16);not null;default:''" json:"phase,omitempty"`
}

// Phases of a cross-store change.
const (
	PhaseIntent  = "intent"
	PhaseOutcome = "outcome"
)

// TableName is the audit log table.
func (Entry) TableName() string { return "admin_audit_log" }

// BeforeCreate assigns an id when the caller did not.
func (e *Entry) BeforeCreate(_ *gorm.DB) error {
	if e.ID == "" {
		e.ID = domain.NewID()
	}
	return nil
}

// Change is what a caller records; Record turns it into an Entry.
type Change struct {
	ActorID      string
	Action       string
	ResourceType string
	ResourceID   string
	Before       any
	After        any
	Reason       string
	Phase        string
}

// ErrNoActor refuses an audit row without a verified operator.
var ErrNoActor = errors.New("adminaudit: actor is required")

// maxReasonLen bounds the free-text reason.
const maxReasonLen = 1000

// NewEntry validates c and encodes its before/after values.
func NewEntry(c Change) (*Entry, error) {
	if strings.TrimSpace(c.ActorID) == "" {
		return nil, ErrNoActor
	}
	if c.Action == "" || c.ResourceType == "" {
		return nil, errors.New("adminaudit: action and resource type are required")
	}
	before, err := encode(c.Before)
	if err != nil {
		return nil, fmt.Errorf("adminaudit: encode before: %w", err)
	}
	after, err := encode(c.After)
	if err != nil {
		return nil, fmt.Errorf("adminaudit: encode after: %w", err)
	}
	reason := truncateRunes(strings.TrimSpace(c.Reason), maxReasonLen)
	return &Entry{
		ActorID: c.ActorID, Action: c.Action, ResourceType: c.ResourceType,
		ResourceID: c.ResourceID, Before: before, After: after, Reason: reason, Phase: c.Phase,
	}, nil
}

// truncateRunes cuts s to at most n bytes without splitting a UTF-8 rune.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := 0
	for i := range s {
		if i > n {
			break
		}
		cut = i
	}
	if cut == 0 && len(s) > 0 {
		return ""
	}
	return s[:cut]
}

func encode(v any) (json.RawMessage, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		if len(t) == 0 {
			return nil, nil
		}
		return t, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if string(b) == "null" {
		return nil, nil
	}
	return b, nil
}

// Filter narrows List. Zero fields match everything.
type Filter struct {
	ResourceType string
	ResourceID   string
	ActorID      string
	Action       string
	// Before and BeforeID page backwards from the last entry of the previous
	// page: entries strictly before (Before, BeforeID) in (created_at, id)
	// order. Without BeforeID, strictly before Before.
	Before   time.Time
	BeforeID string
	Limit    int
}

// Recorder writes audit entries.
type Recorder interface {
	Record(ctx context.Context, c Change) error
}

// Repository persists and lists audit entries.
type Repository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewRepository builds the repository over the crawl database.
func NewRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *Repository {
	return &Repository{db: db}
}

// Record inserts one entry.
func (r *Repository) Record(ctx context.Context, c Change) error {
	e, err := NewEntry(c)
	if err != nil {
		return err
	}
	return RecordTx(r.db(ctx, false), e)
}

// RecordTx inserts e on tx (the caller's transaction).
func RecordTx(tx *gorm.DB, e *Entry) error {
	if err := tx.Create(e).Error; err != nil {
		return fmt.Errorf("adminaudit: insert: %w", err)
	}
	return nil
}

const (
	defaultListLimit = 50
	maxListLimit     = 200
)

// PageSize is the number of entries List returns at most for f.
func (f Filter) PageSize() int {
	switch {
	case f.Limit <= 0:
		return defaultListLimit
	case f.Limit > maxListLimit:
		return maxListLimit
	}
	return f.Limit
}

// List returns entries newest first.
func (r *Repository) List(ctx context.Context, f Filter) ([]Entry, error) {
	limit := f.PageSize()
	q := r.db(ctx, true).Model(&Entry{})
	if f.ResourceType != "" {
		q = q.Where("resource_type = ?", f.ResourceType)
	}
	if f.ResourceID != "" {
		q = q.Where("resource_id = ?", f.ResourceID)
	}
	if f.ActorID != "" {
		q = q.Where("actor_id = ?", f.ActorID)
	}
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	switch {
	case !f.Before.IsZero() && f.BeforeID != "":
		q = q.Where("(created_at, id) < (?, ?)", f.Before, f.BeforeID)
	case !f.Before.IsZero():
		q = q.Where("created_at < ?", f.Before)
	}
	var out []Entry
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("adminaudit: list: %w", err)
	}
	return out, nil
}
