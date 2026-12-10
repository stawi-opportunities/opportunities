package jobqueue

import (
	"errors"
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
	if target == c.CandidateID {
		owner, err := listingOwner(tx, c)
		if err != nil {
			return "", fmt.Errorf("resolve listing key: %w", err)
		}
		if owner != "" {
			target = owner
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

// listingFacts are what domain.SameListing compares for a posting.
func listingFacts(c Canonical) domain.ListingFacts {
	loc, _ := c.Attributes["location_text"].(string)
	return domain.ListingFacts{Kind: c.Kind, Title: c.Title, Company: c.IssuingEntity, Country: c.Country,
		Place: domain.DedupePlace(c.City, loc, c.Country, c.Remote)}
}

// ListingKeyOf is the listing key (domain.ListingKey) a canonical of the
// given source registers. The smoke-test source and employer posts never
// take part: synthetic listings must not join real ones, and a crawled
// copy must never take over, or hide, an employer's own post.
func ListingKeyOf(sourceID, kind, title, issuer, country string) string {
	if sourceID == SmokeTestSourceID || sourceID == EmployerSourceID {
		return ""
	}
	return domain.ListingKey(kind, title, issuer, country)
}

// ListingCandidate is a live canonical holding a listing key.
type ListingCandidate struct {
	CanonicalID   string
	Kind          string
	Title         string
	IssuingEntity *string
	Country       *string
	City          *string
	Remote        bool
	LocationText  *string
}

func (r ListingCandidate) facts() domain.ListingFacts {
	country := deref(r.Country)
	return domain.ListingFacts{Kind: r.Kind, Title: r.Title, Company: deref(r.IssuingEntity), Country: country,
		Place: domain.DedupePlace(deref(r.City), deref(r.LocationText), country, r.Remote)}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ListingCandidates are the live canonicals of kind holding listing key
// key, oldest first.
func ListingCandidates(tx *gorm.DB, key, kind string) ([]ListingCandidate, error) {
	var rows []ListingCandidate
	err := tx.Raw(`SELECT o.canonical_id, o.kind, o.title, o.issuing_entity, o.country, o.city, o.remote,
			o.attributes->>'location_text' AS location_text
		FROM opportunity_listing_keys lk JOIN opportunities o ON o.canonical_id = lk.canonical_id
		WHERE lk.listing_key = ? AND o.status = 'active' AND o.hidden = false AND o.kind = ?
		ORDER BY o.first_seen_at, o.canonical_id`, key, kind).Scan(&rows).Error
	return rows, err
}

// listingOwner is the live canonical a new posting is a formatting variant
// of (domain.SameListing), when the strict dedupe key found none: the
// employer named in the title, a truncated or annotated employer name, a
// reference number, or a town on one copy and only the country on the
// other. A second posting of the opening on the same board joins it too:
// shown twice, it is one listing to a reader. Among several matches the
// oldest wins; a posting naming only its country that matches openings in
// two different towns joins none, since it cannot tell which it is.
//
// No lock serialises this lookup: two first sightings of one opening
// committed at the same instant can still make two canonicals, and the
// setup Job's duplicate merge (catalogfix) joins them on its next run.
func listingOwner(tx *gorm.DB, c Canonical) (string, error) {
	key := ListingKeyOf(c.SourceID, c.Kind, c.Title, c.IssuingEntity, c.Country)
	if key == "" {
		return "", nil
	}
	rows, err := ListingCandidates(tx, key, c.Kind)
	if err != nil {
		return "", err
	}
	return pickListingOwner(listingFacts(c), rows), nil
}

// pickListingOwner applies listingOwner's rule to the candidates, oldest
// first.
func pickListingOwner(posting domain.ListingFacts, rows []ListingCandidate) string {
	owner := ""
	places := map[string]bool{}
	for _, r := range rows {
		f := r.facts()
		if !domain.SameListing(posting, f) {
			continue
		}
		if owner == "" {
			owner = r.CanonicalID
		}
		if f.Place != "" {
			places[f.Place] = true
		}
	}
	if posting.Place == "" && len(places) > 1 {
		return ""
	}
	return owner
}

// ListingMerge is a duplicate canonical and the one it merges into.
type ListingMerge struct {
	Duplicate, Survivor string
}

// PlanListingMerges groups candidates of one listing key (oldest first)
// into openings with the rule listingOwner applies at ingest, and returns
// each later copy with the oldest of its opening. A copy naming only its
// country that matches openings in two towns is merged into neither.
func PlanListingMerges(rows []ListingCandidate) []ListingMerge {
	type opening struct {
		survivor string
		facts    domain.ListingFacts
		place    string
	}
	var openings []*opening
	var merges []ListingMerge
	for _, r := range rows {
		f := r.facts()
		var match []*opening
		places := map[string]bool{}
		for _, o := range openings {
			if domain.SameListing(f, o.facts) && (f.Place == "" || o.place == "" || o.place == f.Place) {
				match = append(match, o)
				if o.place != "" {
					places[o.place] = true
				}
			}
		}
		if len(match) == 0 || (f.Place == "" && len(places) > 1) {
			openings = append(openings, &opening{survivor: r.CanonicalID, facts: f, place: f.Place})
			continue
		}
		if match[0].place == "" {
			match[0].place = f.Place
		}
		merges = append(merges, ListingMerge{Duplicate: r.CanonicalID, Survivor: match[0].survivor})
	}
	return merges
}

// duplicateReasonPrefix starts the hidden_reason of a merged duplicate.
const duplicateReasonPrefix = "duplicate of "

// DuplicateHiddenReason is the hidden_reason of a canonical merged into
// survivor. It is not a system reason, so no crawl unhides it.
func DuplicateHiddenReason(survivor string) string { return duplicateReasonPrefix + survivor }

// DuplicateOf reads the survivor's canonical id from the hidden_reason of a
// merged duplicate (DuplicateHiddenReason). It reports false for any other
// reason.
func DuplicateOf(hiddenReason string) (string, bool) {
	id, ok := strings.CutPrefix(hiddenReason, duplicateReasonPrefix)
	id = strings.TrimSpace(id)
	if !ok || id == "" || strings.ContainsAny(id, " \t\n") {
		return "", false
	}
	return id, true
}

// ErrNotMergeable means a duplicate or its survivor is no longer live.
var ErrNotMergeable = errors.New("jobqueue: duplicate or survivor is not live")

// MergeDuplicate folds the live canonical dup into the live canonical
// survivor on tx: dup's board postings (hard keys), dedupe keys and source
// lineage move to survivor, so its boards' next sightings land there and
// keep it live, and dup is hidden as a duplicate (DuplicateHiddenReason).
// ErrNotMergeable when either is no longer live.
func MergeDuplicate(tx *gorm.DB, dup, survivor string) error {
	if dup == survivor {
		return ErrNotMergeable
	}
	res := tx.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = ?, updated_at = now()
		WHERE canonical_id = ? AND status = 'active' AND hidden = false
		  AND EXISTS (SELECT 1 FROM opportunities s WHERE s.canonical_id = ? AND s.status = 'active' AND s.hidden = false)`,
		DuplicateHiddenReason(survivor), dup, survivor)
	if res.Error != nil {
		return fmt.Errorf("hide duplicate: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return ErrNotMergeable
	}
	steps := []struct {
		what, sql string
		args      []any
	}{
		{"move postings", `UPDATE opportunity_identities SET canonical_id = ? WHERE canonical_id = ?`, []any{survivor, dup}},
		{"move dedupe keys", `UPDATE opportunity_dedupe_keys SET canonical_id = ?, updated_at = now() WHERE canonical_id = ?`, []any{survivor, dup}},
		{"move lineage", `INSERT INTO opportunity_sources (canonical_id, source_id, external_id, apply_url, source_url,
				content_hash, first_seen_at, last_seen_at, last_crawl_run_id, inactive_after, active)
			SELECT ?, source_id, external_id, apply_url, source_url, content_hash, first_seen_at, last_seen_at,
				last_crawl_run_id, inactive_after, active
			FROM opportunity_sources WHERE canonical_id = ? ON CONFLICT DO NOTHING`, []any{survivor, dup}},
		{"drop moved lineage", `DELETE FROM opportunity_sources WHERE canonical_id = ?`, []any{dup}},
		{"drop listing key", `DELETE FROM opportunity_listing_keys WHERE canonical_id = ?`, []any{dup}},
		{"refresh survivor", `UPDATE opportunities s SET last_seen_at = GREATEST(s.last_seen_at, d.last_seen_at), updated_at = now()
			FROM opportunities d WHERE s.canonical_id = ? AND d.canonical_id = ?`, []any{survivor, dup}},
	}
	for _, st := range steps {
		if err := tx.Exec(st.sql, st.args...).Error; err != nil {
			return fmt.Errorf("merge duplicate: %s: %w", st.what, err)
		}
	}
	return nil
}

// storedListing is the stored row's identity after an upsert (RETURNING):
// the creator's title, the merged employer and country.
type storedListing struct {
	Kind          string
	Title         string
	IssuingEntity *string
	Country       *string
	SourceID      *string
}

// listingKey is the canonical's listing key, computed from the stored row.
func (r storedListing) listingKey() string {
	return ListingKeyOf(deref(r.SourceID), r.Kind, r.Title, deref(r.IssuingEntity), deref(r.Country))
}

// SetListingKey stores key as the canonical's listing key, or removes it
// when key is empty.
func SetListingKey(tx *gorm.DB, canonicalID, key string) error {
	if key == "" {
		if err := tx.Exec(`DELETE FROM opportunity_listing_keys WHERE canonical_id = ?`, canonicalID).Error; err != nil {
			return fmt.Errorf("drop listing key: %w", err)
		}
		return nil
	}
	if err := tx.Exec(`INSERT INTO opportunity_listing_keys (canonical_id, listing_key, updated_at) VALUES (?, ?, now())
		ON CONFLICT (canonical_id) DO UPDATE SET listing_key = EXCLUDED.listing_key, updated_at = now()
		WHERE opportunity_listing_keys.listing_key <> EXCLUDED.listing_key`, canonicalID, key).Error; err != nil {
		return fmt.Errorf("register listing key: %w", err)
	}
	return nil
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
