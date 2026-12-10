package jobqueue

import (
	"fmt"
	"sort"
	"strings"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// normalizeCountry stores the country as its ISO-3166 alpha-2 code
// ("SOUTH AFRICA" is ZA), in the column and in attributes. A value that
// names no country is dropped rather than stored. Queue payloads written
// by older crawlers still carry names.
func normalizeCountry(c *Canonical) {
	c.Country = locale.CountryCode(c.Country)
	if c.Attributes == nil {
		return
	}
	if _, ok := c.Attributes["country"]; !ok {
		return
	}
	if c.Country == "" {
		delete(c.Attributes, "country")
		return
	}
	c.Attributes["country"] = c.Country
}

// normalizeRegion stores the region as it may be shown
// (geocode.RegionName): a subdivision name, never a labour-market bucket
// ("southern_africa") or a bare code ("09"), in the column and in
// attributes. Queue payloads written by older crawlers still carry them.
func normalizeRegion(c *Canonical) {
	c.Region = geocode.RegionName(c.Country, c.City, c.Region)
	if c.Attributes == nil {
		return
	}
	if _, ok := c.Attributes["region"]; !ok {
		return
	}
	if c.Region == "" {
		delete(c.Attributes, "region")
		return
	}
	c.Attributes["region"] = c.Region
}

// dedupeKey is the canonical's cross-source identity (domain.BuildDedupeKey).
// The smoke-test source never takes part: its synthetic listings must not
// join, or be joined by, real ones.
func dedupeKey(c Canonical) string {
	if c.SourceID == SmokeTestSourceID {
		return ""
	}
	loc, _ := c.Attributes["location_text"].(string)
	place := domain.DedupePlace(c.City, loc, c.Country, c.Remote)
	return domain.BuildDedupeKey(c.Kind, c.IssuingEntity, c.Title, place, c.Country)
}

// legacyDedupeKey is the key the listing had before the employer normalisers
// were merged (domain.LegacyDedupeKey), or the current key when there is no
// difference, so the identity lookup finds canonicals still registered under
// the old key until their postings next re-register (which retires it).
func legacyDedupeKey(c Canonical, key string) string {
	if key == "" {
		return ""
	}
	loc, _ := c.Attributes["location_text"].(string)
	place := domain.DedupePlace(c.City, loc, c.Country, c.Remote)
	if l := domain.LegacyDedupeKey(c.Kind, c.IssuingEntity, c.Title, place, c.Country); l != "" {
		return l
	}
	return key
}

// resolveIdentity returns the canonical a posting belongs to.
//
// The hard key (one board posting) decides first. A posting never seen
// before joins the canonical owning its cross-source dedupe key when that
// canonical is live (active and visible) and has no listing from this same
// source: a second listing on one board with the same employer, title and
// place is a separate opening, not a duplicate. Otherwise c.CandidateID
// becomes a new canonical. A transaction-scoped advisory lock on the dedupe
// key serialises two boards' first sightings of one listing, so they cannot
// both create a canonical.
func resolveIdentity(tx *gorm.DB, c Canonical, key string) (string, error) {
	legacy := legacyDedupeKey(c, key)
	// The lock comes first, even for a posting already known by its hard
	// key: such a posting re-registers its key afterwards, and must not
	// interleave with another board's first sighting of the same listing.
	// Both the current and the legacy key are locked, in sorted order so two
	// postings that share one of them cannot deadlock, because one listing
	// can be reached through either (a posting still on the old key and one
	// computing the new key).
	if key != "" {
		locks := []string{key}
		if legacy != key {
			locks = append(locks, legacy)
			sort.Strings(locks)
		}
		for _, k := range locks {
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, "dedupe:"+k).Error; err != nil {
				return "", fmt.Errorf("lock dedupe key: %w", err)
			}
		}
	}
	var existing []string
	if err := tx.Raw(`SELECT canonical_id FROM opportunity_identities WHERE hard_key = ?`, c.HardKey).
		Scan(&existing).Error; err != nil {
		return "", fmt.Errorf("resolve identity: %w", err)
	}
	if len(existing) == 1 {
		return existing[0], nil
	}
	target := c.CandidateID
	if key != "" {
		// The current key decides; the legacy key is the fallback for
		// canonicals not yet re-registered. DISTINCT: one canonical can hold
		// both keys and must count once.
		owners, err := dedupeOwners(tx, c, key)
		if err == nil && len(owners) == 0 && legacy != key {
			owners, err = dedupeOwners(tx, c, legacy)
		}
		if err != nil {
			return "", fmt.Errorf("resolve dedupe key: %w", err)
		}
		if len(owners) == 1 {
			target = owners[0]
		}
	}
	var canonicalID string
	if err := tx.Raw(`INSERT INTO opportunity_identities (hard_key, canonical_id) VALUES (?, ?)
		ON CONFLICT (hard_key) DO UPDATE SET hard_key=EXCLUDED.hard_key
		RETURNING canonical_id`, c.HardKey, target).Scan(&canonicalID).Error; err != nil {
		return "", fmt.Errorf("resolve identity: %w", err)
	}
	return canonicalID, nil
}

// dedupeOwners are the live canonicals of c's kind that own key and have no
// listing from c's source.
func dedupeOwners(tx *gorm.DB, c Canonical, key string) ([]string, error) {
	var owners []string
	err := tx.Raw(`SELECT DISTINCT dk.canonical_id FROM opportunity_dedupe_keys dk
		JOIN opportunities o ON o.canonical_id = dk.canonical_id
		WHERE dk.dedupe_key = ? AND o.status = 'active' AND o.hidden = false AND o.kind = ?
		  AND NOT EXISTS (SELECT 1 FROM opportunity_sources os
			WHERE os.canonical_id = dk.canonical_id AND os.source_id = ?)`,
		key, c.Kind, c.SourceID).Scan(&owners).Error
	return owners, err
}

// registerDedupeKey records canonicalID as the owner of its dedupe key, so
// a later board's listing can join it, and retires the keys this posting
// (hardKey) registered before its title or place changed (or that it no
// longer qualifies for: key == ""). An owner that is still live keeps the
// key; one that closed or was hidden hands it over, so a re-posted listing
// does not revive a closed canonical. Keys written before hard keys were
// recorded (hard_key null) are adopted by the posting that re-registers
// them and cannot be retired until then.
func registerDedupeKey(tx *gorm.DB, key, legacy, canonicalID, hardKey string) error {
	key = strings.TrimSpace(key)
	if key != "" {
		if err := tx.Exec(`INSERT INTO opportunity_dedupe_keys (dedupe_key, canonical_id, hard_key) VALUES (?, ?, ?)
			ON CONFLICT (dedupe_key) DO UPDATE SET canonical_id = EXCLUDED.canonical_id,
				hard_key = COALESCE(opportunity_dedupe_keys.hard_key, EXCLUDED.hard_key), updated_at = now()
			WHERE (opportunity_dedupe_keys.canonical_id <> EXCLUDED.canonical_id
				AND NOT EXISTS (SELECT 1 FROM opportunities o
					WHERE o.canonical_id = opportunity_dedupe_keys.canonical_id AND o.status = 'active' AND o.hidden = false))
			   OR (opportunity_dedupe_keys.canonical_id = EXCLUDED.canonical_id AND opportunity_dedupe_keys.hard_key IS NULL)`,
			key, canonicalID, hardKey).Error; err != nil {
			return fmt.Errorf("register dedupe key: %w", err)
		}
	}
	if err := tx.Exec(`DELETE FROM opportunity_dedupe_keys WHERE canonical_id = ? AND hard_key = ? AND dedupe_key <> ?`,
		canonicalID, hardKey, key).Error; err != nil {
		return fmt.Errorf("retire stale dedupe keys: %w", err)
	}
	// Runs only when this posting registers a current key that differs from
	// its legacy key: the canonical's legacy row (see domain.LegacyDedupeKey)
	// goes too, including rows with no hard key, which the hard-key
	// retirement above can never match. A posting whose key is empty keeps
	// its legacy rows until it registers one.
	if key != "" && legacy != "" && legacy != key {
		if err := tx.Exec(`DELETE FROM opportunity_dedupe_keys WHERE canonical_id = ? AND dedupe_key = ? AND hard_key IS NULL`,
			canonicalID, legacy).Error; err != nil {
			return fmt.Errorf("retire legacy dedupe key: %w", err)
		}
	}
	return nil
}
