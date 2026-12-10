package catalogfix

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// RepairRecord is the audit trail of a one-time catalog backfill: one row
// per serving row a fixture changed, with the values before and after and
// why. A fixture writes it in the same transaction as the change.
//
// The unique (fixture, canonical_id) index makes each fixture change a row
// at most once. A fixture claims the row first (Claim), and only a claim
// that inserted the audit row goes on to change it, so a re-run of the
// setup Job, or two setup Jobs at once, change nothing twice. A fixture
// whose rule changes takes a new name ("ad-script-strip/v2").
type RepairRecord struct {
	domain.BaseModel `gorm:"embedded"`
	Fixture          string          `gorm:"type:varchar(64);not null;uniqueIndex:catalog_repairs_fixture_row_idx,priority:1"`
	CanonicalID      string          `gorm:"type:varchar(20);not null;uniqueIndex:catalog_repairs_fixture_row_idx,priority:2;index"`
	Action           string          `gorm:"type:varchar(32);not null"`
	Before           json.RawMessage `gorm:"type:jsonb"`
	After            json.RawMessage `gorm:"type:jsonb"`
	Reason           string          `gorm:"type:text;not null;default:''"`
}

// TableName is the catalog repair log.
func (RepairRecord) TableName() string { return "catalog_repairs" }

// Schema is the gorm models this package owns in the product database.
func Schema() []any { return []any{&RepairRecord{}} }

// Repair is one change a fixture is about to make.
type Repair struct {
	Fixture     string
	CanonicalID string
	Action      string
	Before      any
	After       any
	Reason      string
}

// Claim records r on tx unless the fixture already changed this row. It
// reports whether the caller owns the change: false means a previous run
// (or a concurrent one) already did it, and the caller must leave the row
// alone. Call it inside the transaction that makes the change, so the
// audit row and the change commit or roll back together.
func Claim(tx *gorm.DB, r Repair) (bool, error) {
	if strings.TrimSpace(r.Fixture) == "" || strings.TrimSpace(r.CanonicalID) == "" || strings.TrimSpace(r.Action) == "" {
		return false, errors.New("catalogfix: repair needs a fixture, a canonical id and an action")
	}
	before, err := encodeJSON(r.Before)
	if err != nil {
		return false, fmt.Errorf("catalogfix: encode before: %w", err)
	}
	after, err := encodeJSON(r.After)
	if err != nil {
		return false, fmt.Errorf("catalogfix: encode after: %w", err)
	}
	rec := RepairRecord{
		Fixture: r.Fixture, CanonicalID: r.CanonicalID, Action: r.Action,
		Before: before, After: after, Reason: r.Reason,
	}
	res := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "fixture"}, {Name: "canonical_id"}},
		DoNothing: true,
	}).Create(&rec)
	if res.Error != nil {
		return false, fmt.Errorf("catalogfix: record repair: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func encodeJSON(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		if len(raw) == 0 {
			return nil, nil
		}
		return raw, nil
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
