package catalogfix

import (
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// duplicatesFixture names the duplicate merge in catalog_repairs.
const duplicatesFixture = "duplicate-listings/v1"

type listingKeyRow struct {
	CanonicalID   string
	Kind          string
	Title         string
	IssuingEntity *string
	Country       *string
	SourceID      *string
	ListingKey    *string
}

// mergeDuplicateListings joins live listings that are one opening shown
// more than once (jobqueue.PlanListingMerges): the same employer, title and
// country formatted differently on two boards, or posted twice on one, of
// which one copy names a town and another only the country. It first gives
// every live listing its listing key, so ingest finds the stored listings
// a later posting is a copy of. Each merge is claimed in catalog_repairs
// and done in the same transaction (jobqueue.MergeDuplicate): the duplicate
// is hidden as "duplicate of <survivor>" and its postings and lineage move
// to the survivor. It returns how many duplicates were merged.
func mergeDuplicateListings(db *gorm.DB) (int, error) {
	if err := registerListingKeys(db); err != nil {
		return 0, err
	}
	var keys []struct {
		ListingKey string
		Kind       string
	}
	if err := db.Raw(`SELECT lk.listing_key, o.kind FROM opportunity_listing_keys lk
		JOIN opportunities o ON o.canonical_id = lk.canonical_id
		WHERE o.status = 'active' AND o.hidden = false
		GROUP BY lk.listing_key, o.kind HAVING count(*) > 1
		ORDER BY lk.listing_key, o.kind`).Scan(&keys).Error; err != nil {
		return 0, fmt.Errorf("duplicate listing keys: %w", err)
	}
	merged := 0
	for _, k := range keys {
		rows, err := jobqueue.ListingCandidates(db, k.ListingKey, k.Kind)
		if err != nil {
			return merged, err
		}
		for _, m := range jobqueue.PlanListingMerges(rows) {
			ok, err := mergeOne(db, m, rows)
			if err != nil {
				return merged, err
			}
			if ok {
				merged++
			}
		}
	}
	return merged, nil
}

func mergeOne(db *gorm.DB, m jobqueue.ListingMerge, rows []jobqueue.ListingCandidate) (bool, error) {
	var dup, survivor jobqueue.ListingCandidate
	for _, r := range rows {
		switch r.CanonicalID {
		case m.Duplicate:
			dup = r
		case m.Survivor:
			survivor = r
		}
	}
	type side struct {
		CanonicalID string  `json:"canonical_id"`
		Title       string  `json:"title"`
		Employer    *string `json:"employer,omitempty"`
		Country     *string `json:"country,omitempty"`
		City        *string `json:"city,omitempty"`
		Location    *string `json:"location_text,omitempty"`
	}
	view := func(r jobqueue.ListingCandidate) side {
		return side{r.CanonicalID, r.Title, r.IssuingEntity, r.Country, r.City, r.LocationText}
	}
	done := false
	err := db.Transaction(func(tx *gorm.DB) error {
		owned, err := Claim(tx, Repair{
			Fixture: duplicatesFixture, CanonicalID: m.Duplicate, Action: "merge",
			Before: view(dup), After: map[string]any{"merged_into": view(survivor)},
			Reason: "one opening shown twice: same employer, title and country, formatted differently",
		})
		if err != nil || !owned {
			return err
		}
		if err := jobqueue.MergeDuplicate(tx, m.Duplicate, m.Survivor); err != nil {
			return err
		}
		done = true
		return nil
	})
	if errors.Is(err, jobqueue.ErrNotMergeable) {
		// Hidden or closed since it was read: left for the next run.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("merge %s into %s: %w", m.Duplicate, m.Survivor, err)
	}
	return done, nil
}

// registerListingKeys brings every live listing's listing key up to date
// (listings stored before the key existed have none).
func registerListingKeys(db *gorm.DB) error {
	after := ""
	for {
		var rows []listingKeyRow
		if err := db.Raw(`SELECT o.canonical_id, o.kind, o.title, o.issuing_entity, o.country, o.source_id, lk.listing_key
			FROM opportunities o LEFT JOIN opportunity_listing_keys lk ON lk.canonical_id = o.canonical_id
			WHERE o.canonical_id > ? AND o.status = 'active' AND o.hidden = false
			ORDER BY o.canonical_id LIMIT ?`, after, batchSize).Scan(&rows).Error; err != nil {
			return fmt.Errorf("read listing keys: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		after = rows[len(rows)-1].CanonicalID
		err := db.Transaction(func(tx *gorm.DB) error {
			for _, r := range rows {
				key := jobqueue.ListingKeyOf(deref(r.SourceID), r.Kind, r.Title, deref(r.IssuingEntity), deref(r.Country))
				if key == deref(r.ListingKey) {
					continue
				}
				if err := jobqueue.SetListingKey(tx, r.CanonicalID, key); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
}
