package jobqueue

import (
	"fmt"

	"gorm.io/gorm"
)

// A listing enriched from its destination (pkg/destination) carries
// attributes.destination: the board apply URLs the enrichment read
// (listing_urls), the fields the destination supplied (fields.<name> =
// "destination") and its status. While a board still sends one of those
// apply URLs, the catalogue upsert keeps the destination's fields instead
// of reverting them to the board's copy, and keeps a listing the
// destination closed closed. A board sending a new apply URL is new
// information: its values apply, and the enrichment re-reads the listing.

// destinationLockedSQL is true in the catalogue upsert when the stored
// destination field must be kept.
func destinationLockedSQL(field string) string {
	return `(opportunities.attributes->'destination'->'listing_urls' @> jsonb_build_array(EXCLUDED.apply_url)
		AND opportunities.attributes->'destination'->'fields'->>'` + field + `' = 'destination')`
}

// destinationClosedSQL is true when the destination closed the listing.
const destinationClosedSQL = `(opportunities.attributes->'destination'->'listing_urls' @> jsonb_build_array(EXCLUDED.apply_url)
		AND opportunities.attributes->'destination'->>'status' = 'closed')`

// keepDestination wraps a column's merge expression: the stored value wins
// while the destination holds the field.
func keepDestination(field, column, merge string) string {
	return `CASE WHEN ` + destinationLockedSQL(field) + ` THEN opportunities.` + column + ` ELSE ` + merge + ` END`
}

// destinationHoldsDescription reports whether the stored description comes
// from the listing's destination for a board observation with applyURL:
// the peel plan then keeps the stored description state.
func destinationHoldsDescription(tx *gorm.DB, canonicalID, applyURL string) (bool, error) {
	var held []bool
	if err := tx.Raw(`SELECT COALESCE(attributes->'destination'->'listing_urls' @> jsonb_build_array(?::text)
			AND attributes->'destination'->'fields'->>'description' = 'destination', false)
		FROM opportunities WHERE canonical_id = ?`, applyURL, canonicalID).Scan(&held).Error; err != nil {
		return false, fmt.Errorf("load destination lock: %w", err)
	}
	return len(held) == 1 && held[0], nil
}
