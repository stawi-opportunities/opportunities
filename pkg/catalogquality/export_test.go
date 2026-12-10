package catalogquality

import (
	"context"

	"gorm.io/gorm"
)

// ApplyEmploymentChange applies the employment-type change the backfill
// plans for a row it read with employment_type = read (and no attribute),
// so a test can stage a row that changed since the read.
func ApplyEmploymentChange(ctx context.Context, db *gorm.DB, id, read, to string) (int, error) {
	n, _, _, err := apply(ctx, db, []*change{{
		id: id, action: ActionEmploymentType, reason: "test",
		set: "employment_type = NULLIF(?, '')", setArgs: []any{to},
		where:     "employment_type IS NOT DISTINCT FROM ? AND attributes->>'employment_type' IS NOT DISTINCT FROM ?",
		whereArgs: []any{&read, (*string)(nil)},
		before:    map[string]any{"employment_type": read},
		after:     map[string]any{"employment_type": to},
	}})
	return n, err
}
