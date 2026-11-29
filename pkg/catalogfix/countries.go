package catalogfix

import (
	"strings"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/normalize"
)

type countryRow struct {
	CanonicalID  string
	Country      *string
	City         *string
	Region       *string
	LocationText *string
}

// fixCountries stores every country as its ISO-3166 alpha-2 code, as ingest
// now does (normalize.ResolveCountry): a name or alpha-3 code ("SOUTH
// AFRICA") becomes the code, and a row with no country takes the one its
// city, region or location text names ("London", "Paris, France"). Older
// ingest kept extracted names verbatim and never read the location text, so
// most listings of boards without a country of their own had none. A value
// naming no country, with nothing to infer it from, is cleared.
func fixCountries(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var rows []countryRow
		if err := db.Raw(`SELECT canonical_id, country, city, region, attributes->>'location_text' AS location_text
			FROM opportunities
			WHERE canonical_id > ? AND (country IS NULL OR country NOT IN ?)
			ORDER BY canonical_id LIMIT ?`, after, locale.ValidCountryCodes(), batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		err := db.Transaction(func(tx *gorm.DB) error {
			for _, r := range rows {
				anchor := &domain.Location{Country: deref(r.Country), City: deref(r.City), Region: deref(r.Region)}
				code := normalize.ResolveCountry(anchor, deref(r.LocationText), "")
				if code == "" && r.Country == nil {
					continue
				}
				var country *string
				if code != "" {
					country = &code
				}
				patch, drop := map[string]any{}, []string{}
				setOrDrop(patch, &drop, "country", country)
				if err := updateRow(tx, r.CanonicalID, `country = ?`, []any{country}, patch, drop); err != nil {
					return err
				}
				changed++
			}
			return nil
		})
		if err != nil {
			return changed, err
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
