package catalogfix

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// MojibakeFixture names the backfill that repairs double-encoded text
// (catalog_repairs.fixture).
const MojibakeFixture = "mojibake-repair/v1"

// mojibakeColumns are the stored text columns a feed's double-encoded text
// reaches. The hard key lives in opportunity_identities and is not touched,
// so a repaired row keeps its identity (crawlaccept builds it from the
// feed's text too).
var mojibakeColumns = []string{"title", "description", "how_to_apply", "description_raw", "issuing_entity", "city", "region"}

// mojibakeCandidateSQL selects rows holding a lead character of the broken
// sequences (domain.RepairMojibake decides).
const mojibakeCandidateSQL = `(title ~ '[ÂÃâ]' OR description ~ '[ÂÃâ]' OR how_to_apply ~ '[ÂÃâ]'
	OR description_raw ~ '[ÂÃâ]' OR issuing_entity ~ '[ÂÃâ]' OR city ~ '[ÂÃâ]' OR region ~ '[ÂÃâ]'
	OR attributes::text ~ '[ÂÃâ]')`

type mojibakeRow struct {
	CanonicalID    string
	Title          string
	Description    *string
	HowToApply     *string
	DescriptionRaw *string
	IssuingEntity  *string
	City           *string
	Region         *string
	Attributes     []byte
	UpdatedAt      time.Time
}

func (r mojibakeRow) columns() map[string]*string {
	return map[string]*string{
		"title": &r.Title, "description": r.Description, "how_to_apply": r.HowToApply,
		"description_raw": r.DescriptionRaw, "issuing_entity": r.IssuingEntity, "city": r.City, "region": r.Region,
	}
}

// repairMojibake repairs text a feed decoded as Latin-1 and encoded again
// ("SGS â\u0080\u0093 the world's", "testing,Â inspection"), as ingest now
// does (domain.RepairMojibake): RemoteOK served most of its descriptions
// like that. Each repaired row is claimed in catalog_repairs, with the
// fields before and after, in the transaction that changes it: a re-run
// changes nothing, and a row changed since it was read is left for the
// next run.
func repairMojibake(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var rows []mojibakeRow
		if err := db.Raw(`SELECT canonical_id, title, description, how_to_apply, description_raw, issuing_entity,
				city, region, attributes, updated_at FROM opportunities
			WHERE canonical_id > ? AND `+mojibakeCandidateSQL+`
			ORDER BY canonical_id LIMIT ?`, after, batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		for _, r := range rows {
			repaired, err := repairMojibakeRow(db, r)
			if err != nil {
				return changed, err
			}
			if repaired {
				changed++
			}
		}
	}
}

func repairMojibakeRow(db *gorm.DB, r mojibakeRow) (bool, error) {
	before, after := map[string]any{}, map[string]any{}
	set := map[string]any{}
	for _, col := range mojibakeColumns {
		v := r.columns()[col]
		if v == nil {
			continue
		}
		if fixed := domain.RepairMojibake(*v); fixed != *v {
			before[col], after[col], set[col] = *v, fixed, fixed
		}
	}
	attrPatch, attrBefore, err := repairAttributes(r.Attributes)
	if err != nil {
		return false, fmt.Errorf("attributes of %s: %w", r.CanonicalID, err)
	}
	if len(attrPatch) > 0 {
		before["attributes"], after["attributes"] = attrBefore, attrPatch
	}
	if len(before) == 0 {
		return false, nil
	}
	repaired := false
	err = db.Transaction(func(tx *gorm.DB) error {
		claimed, err := Claim(tx, Repair{
			Fixture: MojibakeFixture, CanonicalID: r.CanonicalID, Action: "repair_text",
			Before: before, After: after,
			Reason: "text double-encoded by its feed (UTF-8 read as Latin-1 and encoded again)",
		})
		if err != nil || !claimed {
			return err
		}
		rawPatch, err := json.Marshal(attrPatch)
		if err != nil {
			return err
		}
		set["attributes"] = gorm.Expr("attributes || ?::jsonb", string(rawPatch))
		set["updated_at"] = gorm.Expr("now()")
		res := tx.Table("opportunities").Where("canonical_id = ? AND updated_at = ?", r.CanonicalID, r.UpdatedAt).Updates(set)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errRowMoved
		}
		repaired = true
		return nil
	})
	if errors.Is(err, errRowMoved) {
		return false, nil
	}
	return repaired, err
}

// repairAttributes returns the repaired top-level string (and string list)
// attributes, and their values before.
func repairAttributes(raw []byte) (map[string]any, map[string]any, error) {
	patch, before := map[string]any{}, map[string]any{}
	if len(raw) == 0 {
		return patch, before, nil
	}
	var attrs map[string]any
	if err := json.Unmarshal(raw, &attrs); err != nil {
		// Not an object (never written by ingest): its attributes are left
		// alone rather than holding back every other repair.
		return patch, before, nil //nolint:nilerr // see above
	}
	for k, v := range attrs {
		switch x := v.(type) {
		case string:
			if fixed := domain.RepairMojibake(x); fixed != x {
				patch[k], before[k] = fixed, x
			}
		case []any:
			out, diff := make([]any, len(x)), false
			for i, e := range x {
				out[i] = e
				if s, ok := e.(string); ok {
					if fixed := domain.RepairMojibake(s); fixed != s {
						out[i], diff = fixed, true
					}
				}
			}
			if diff {
				patch[k], before[k] = out, x
			}
		}
	}
	return patch, before, nil
}
