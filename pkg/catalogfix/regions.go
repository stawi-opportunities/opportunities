package catalogfix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/geocode"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// regionsFixture names the region repair in catalog_repairs.
const regionsFixture = "region-names/v1"

// regionCandidateSQL finds rows whose region, attributes.region or
// attributes.location_text may hold what ingest no longer stores: a
// labour-market bucket ("southern_africa") or a bare subdivision code
// ("09", "GP", "ESYE21"). geocode.RegionName decides what changes.
const regionCandidateSQL = `(
	o.region ~ '^[A-Z0-9]{1,3}$' OR (o.region ~ '^[A-Z0-9]{1,8}$' AND o.region ~ '[0-9]') OR o.region ~ '^[a-z]+([_-][a-z]+)*$'
	OR o.attributes->>'region' ~ '^[A-Z0-9]{1,3}$' OR (o.attributes->>'region' ~ '^[A-Z0-9]{1,8}$' AND o.attributes->>'region' ~ '[0-9]')
	OR o.attributes->>'region' ~ '^[a-z]+([_-][a-z]+)*$'
	OR o.attributes->>'location_text' ~ '(^|,)\s*[a-z]+([_-][a-z]+)*\s*(,|$)')`

type regionRow struct {
	CanonicalID  string
	Country      *string
	City         *string
	Region       *string
	AttrRegion   *string
	LocationText *string
}

// FixRegions rewrites the stored region of listings older ingest left as
// a bucket or a code: a code of the listing's city (or one the country's
// cities share) becomes the subdivision name, anything else code-like or a
// bucket is cleared, in the column and in attributes.region. Bucket
// segments are dropped from attributes.location_text ("southern_africa,
// MW" is "MW"). The posting's identity (opportunity_identities, hard keys)
// is never touched: only display values change.
//
// Each row is claimed in catalog_repairs (region-names/v1) with the values
// before and after, in the transaction that changes it, and the update is
// a compare-and-set on the values read, so a crawl that rewrote the row
// meanwhile wins and a re-run changes nothing.
func FixRegions(ctx context.Context, db *gorm.DB) (int, error) {
	db = db.WithContext(ctx)
	changed, after := 0, ""
	for {
		var rows []regionRow
		if err := db.Raw(`SELECT o.canonical_id, o.country, o.city, o.region,
				o.attributes->>'region' AS attr_region, o.attributes->>'location_text' AS location_text
			FROM opportunities o
			WHERE o.canonical_id > ? AND `+regionCandidateSQL+`
			  AND NOT EXISTS (SELECT 1 FROM catalog_repairs r WHERE r.fixture = ? AND r.canonical_id = o.canonical_id)
			ORDER BY o.canonical_id LIMIT ?`, after, regionsFixture, batchSize).Scan(&rows).Error; err != nil {
			return changed, fmt.Errorf("catalogfix: region candidates: %w", err)
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		for _, r := range rows {
			ok, err := fixRegionRow(db, r)
			if err != nil {
				return changed, err
			}
			if ok {
				changed++
			}
		}
	}
}

// regionChange is the before or after of one row's place values; a nil
// pointer field is a removed value (JSON null).
type regionChange map[string]*string

func fixRegionRow(db *gorm.DB, r regionRow) (bool, error) {
	country, city := deref(r.Country), deref(r.City)
	before, afterVals := regionChange{}, regionChange{}

	newRegion := optional(geocode.RegionName(country, city, deref(r.Region)))
	if !sameOpt(newRegion, r.Region) {
		before["region"], afterVals["region"] = r.Region, newRegion
	}
	newAttr := r.AttrRegion
	if r.AttrRegion != nil {
		newAttr = optional(geocode.RegionName(country, city, *r.AttrRegion))
		if !sameOpt(newAttr, r.AttrRegion) {
			before["attr_region"], afterVals["attr_region"] = r.AttrRegion, newAttr
		}
	}
	newLoc := r.LocationText
	if r.LocationText != nil {
		newLoc = optional(withoutBuckets(*r.LocationText))
		if !sameOpt(newLoc, r.LocationText) {
			before["location_text"], afterVals["location_text"] = r.LocationText, newLoc
		}
	}
	if len(afterVals) == 0 {
		return false, nil
	}

	patch, drop := map[string]any{}, []string{}
	if _, ok := afterVals["attr_region"]; ok {
		setOrDrop(patch, &drop, "region", newAttr)
	}
	if _, ok := afterVals["location_text"]; ok {
		setOrDrop(patch, &drop, "location_text", newLoc)
	}
	rawPatch, rawDrop, err := patchJSON(patch, drop)
	if err != nil {
		return false, err
	}

	done := false
	err = db.Transaction(func(tx *gorm.DB) error {
		claimed, err := Claim(tx, Repair{
			Fixture: regionsFixture, CanonicalID: r.CanonicalID, Action: "region.display",
			Before: before, After: afterVals,
			Reason: "a labour-market bucket or a bare subdivision code is no place to show",
		})
		if err != nil || !claimed {
			return err
		}
		res := tx.Exec(`UPDATE opportunities SET region = ?,
				attributes = (attributes - ARRAY(SELECT jsonb_array_elements_text(?::jsonb))) || ?::jsonb,
				updated_at = now()
			WHERE canonical_id = ? AND region IS NOT DISTINCT FROM ?
			  AND attributes->>'region' IS NOT DISTINCT FROM ? AND attributes->>'location_text' IS NOT DISTINCT FROM ?`,
			newRegion, rawDrop, rawPatch, r.CanonicalID, r.Region, r.AttrRegion, r.LocationText)
		if res.Error != nil {
			return fmt.Errorf("catalogfix: region update: %w", res.Error)
		}
		if res.RowsAffected != 1 {
			// Rewritten since it was read: leave it (and the claim) to the
			// next run.
			return errRegionRowMoved
		}
		done = true
		return nil
	})
	if errors.Is(err, errRegionRowMoved) {
		return false, nil
	}
	return done, err
}

// withoutBuckets drops labour-market bucket segments from a location
// text; a text with none is returned as stored.
func withoutBuckets(text string) string {
	segs := strings.Split(text, ",")
	out := make([]string, 0, len(segs))
	dropped := false
	for _, s := range segs {
		s = strings.TrimSpace(s)
		if locale.IsGeoBucket(s) {
			dropped = true
			continue
		}
		if s != "" {
			out = append(out, s)
		}
	}
	if !dropped {
		return text
	}
	return strings.Join(out, ", ")
}

// errRegionRowMoved rolls back a claim whose row changed since it was read.
var errRegionRowMoved = errors.New("catalogfix: row changed before its region was repaired")

func patchJSON(patch map[string]any, drop []string) (string, string, error) {
	rawPatch, err := json.Marshal(patch)
	if err != nil {
		return "", "", err
	}
	rawDrop, err := json.Marshal(drop)
	if err != nil {
		return "", "", err
	}
	return string(rawPatch), string(rawDrop), nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func sameOpt(a, b *string) bool {
	if a == nil || b == nil {
		return (a == nil || *a == "") && (b == nil || *b == "")
	}
	return *a == *b
}
