// Package transparency aggregates verified placement outcomes, recorded
// refunds and removed scam listings into a daily, privacy-safe public
// snapshot. Figures below the small-group threshold are withheld before
// they are persisted or served.
package transparency

import (
	"encoding/json"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// SnapshotTableName is the daily public transparency snapshot table.
const SnapshotTableName = "public_transparency_snapshots"

// SnapshotRecord is the daily persisted snapshot. One row per UTC date;
// rerunning the daily schedule updates that day's row in place through the
// unique snapshot_date index (no locks).
type SnapshotRecord struct {
	// domain.BaseModel keeps this shared product table untenanted (no RLS):
	// the snapshot is global aggregate data, not partition-owned.
	domain.BaseModel `gorm:"embedded"`
	// SnapshotDate is the UTC date (YYYY-MM-DD) the snapshot was generated for.
	SnapshotDate string    `gorm:"type:text;not null;uniqueIndex:public_transparency_snapshots_date_idx"`
	GeneratedAt  time.Time `gorm:"not null"`
	WindowDays   int       `gorm:"not null"`
	// SuppressionThreshold is the minimum cell size k applied before the
	// payload was stored. Suppressed raw values are never persisted in Payload.
	SuppressionThreshold int64 `gorm:"not null"`
	// Payload is the exact public JSON served by GET /transparency.
	Payload json.RawMessage `gorm:"type:jsonb;not null"`
}

// TableName is the gorm table name.
func (SnapshotRecord) TableName() string { return SnapshotTableName }

// Schema is this package's models, AutoMigrated by matching's setup Job with
// the rest of the product schema.
func Schema() []any { return []any{&SnapshotRecord{}} }
