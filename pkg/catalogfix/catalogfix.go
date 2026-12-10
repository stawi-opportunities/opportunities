// Package catalogfix repairs serving rows written before the ingest
// normalisation learned to clean them: entity-escaped and shouted titles,
// countries stored as names or missing, a board's placeholder country
// (Andorra for "no location"), a board's
// synthetic deadline (crawl day + 30), job rows with no category,
// procurement notices stored as jobs, text a feed double-encoded, and ad or
// tracking script text in descriptions (StripAdScripts, audited in the
// repair log). Copies of one opening are merged, and seekers' saved jobs
// and tracked applications move from each copy to the one that survived.
//
// Run is an idempotent data fixture. The product setup Job runs it after
// the schema migration, so every release repairs whatever older code left
// behind, and a second run changes nothing.
package catalogfix

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

// batchSize bounds each read and update transaction on the live table.
const batchSize = 500

// Report counts the rows each repair changed.
type Report struct {
	Titles     int `json:"titles"`
	Locations  int `json:"locations"`
	Deadlines  int `json:"deadlines"`
	Relabelled int `json:"relabelled"`
	Categories int `json:"categories"`
	Countries  int `json:"countries"`
	Regions    int `json:"regions"`
	// TitleEmployers counts "Role at Employer" titles split from their employer.
	TitleEmployers int `json:"title_employers"`
	// ProcurementNotices counts job rows hidden as procurement notices.
	ProcurementNotices int `json:"procurement_notices"`
	// Mojibake counts rows whose double-encoded text was repaired.
	Mojibake int `json:"mojibake"`
	// AdScripts counts rows cleaned of ad and tracking script text.
	AdScripts int `json:"ad_scripts"`
	// Duplicates counts listings merged into another copy of their opening.
	Duplicates int `json:"duplicates"`
	// DuplicateReferences counts seekers' saved jobs and tracked
	// applications moved (or, for a save the survivor already had, dropped)
	// from a merged duplicate to its survivor.
	DuplicateReferences int `json:"duplicate_references"`
}

// Run applies every repair to the opportunities table of db.
func Run(ctx context.Context, db *gorm.DB) (Report, error) {
	db = db.WithContext(ctx)
	var rep Report
	var err error
	// Double-encoded text first: every later repair reads the text.
	if rep.Mojibake, err = repairMojibake(db); err != nil {
		return rep, fmt.Errorf("catalogfix: mojibake: %w", err)
	}
	// Categories next: a shouted title classifies on its original casing
	// (an all-capitals "IT" is read in context), before fixTitles recases it.
	if rep.Relabelled, err = fixCategoryLabels(db); err != nil {
		return rep, fmt.Errorf("catalogfix: category labels: %w", err)
	}
	if rep.Categories, err = fixCategories(db); err != nil {
		return rep, fmt.Errorf("catalogfix: categories: %w", err)
	}
	// Countries before placeholder countries: that repair takes a source's
	// usual country from its other rows, which must be codes by then.
	if rep.Countries, err = fixCountries(db); err != nil {
		return rep, fmt.Errorf("catalogfix: countries: %w", err)
	}
	if rep.Regions, err = FixRegions(ctx, db); err != nil {
		return rep, err
	}
	if rep.Titles, err = fixTitles(db); err != nil {
		return rep, fmt.Errorf("catalogfix: titles: %w", err)
	}
	// After fixTitles: the split reads the cleaned title.
	if rep.TitleEmployers, err = fixTitleEmployers(db); err != nil {
		return rep, fmt.Errorf("catalogfix: title employers: %w", err)
	}
	if rep.Locations, err = fixPlaceholderCountries(db); err != nil {
		return rep, fmt.Errorf("catalogfix: locations: %w", err)
	}
	if rep.Deadlines, err = fixBoardDefaultDeadlines(db); err != nil {
		return rep, fmt.Errorf("catalogfix: deadlines: %w", err)
	}
	if rep.ProcurementNotices, err = hideProcurementNotices(db); err != nil {
		return rep, fmt.Errorf("catalogfix: procurement notices: %w", err)
	}
	if rep.AdScripts, err = StripAdScripts(ctx, db); err != nil {
		return rep, err
	}
	// Last: duplicates compare the titles, employers and countries the
	// repairs above have cleaned.
	if rep.Duplicates, err = mergeDuplicateListings(db); err != nil {
		return rep, fmt.Errorf("catalogfix: duplicates: %w", err)
	}
	// After the merge: seekers' saves and applications follow every
	// duplicate, this run's merges included, to its survivor.
	if rep.DuplicateReferences, err = repointDuplicateReferences(db); err != nil {
		return rep, fmt.Errorf("catalogfix: duplicate references: %w", err)
	}
	return rep, nil
}

type titleRow struct {
	CanonicalID   string
	Title         string
	IssuingEntity *string
}

// fixTitles decodes entities and recases shouted titles (domain.CleanTitle)
// and decodes employer names. Candidates are rows with an entity or a run
// of four capitals; the Go cleaner decides what actually changes.
func fixTitles(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var rows []titleRow
		if err := db.Raw(`SELECT canonical_id, title, issuing_entity FROM opportunities
			WHERE canonical_id > ?
			  AND (title ~ '&#{0,1}[0-9A-Za-z]+;' OR title ~ '[[:upper:]]{4}' OR issuing_entity ~ '&#{0,1}[0-9A-Za-z]+;')
			ORDER BY canonical_id LIMIT ?`, after, batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		err := db.Transaction(func(tx *gorm.DB) error {
			for _, r := range rows {
				title := domain.CleanTitle(r.Title)
				issuer := r.IssuingEntity
				if issuer != nil {
					clean := domain.DecodeEntities(*issuer)
					issuer = &clean
				}
				if title == r.Title && (issuer == nil || *issuer == *r.IssuingEntity) {
					continue
				}
				patch := map[string]any{"title": title}
				if issuer != nil {
					patch["issuing_entity"] = *issuer
				}
				if err := updateRow(tx, r.CanonicalID, `title = ?, issuing_entity = ?`, []any{title, issuer}, patch, nil); err != nil {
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

type placeholderRow struct {
	CanonicalID string
	Country     string
	SourceID    *string
	City        *string
	Region      *string
}

// fixPlaceholderCountries replaces a placeholder country with the country
// most of the same source's other listings carry (a national board's
// listings are local). Only the board's "Unspecified" pattern qualifies: no
// town, no region but the country's own name, and a source with another
// country; anything else may be a genuine Andorran listing and is kept.
// A region or city that only repeats the placeholder's name is cleared.
func fixPlaceholderCountries(db *gorm.DB) (int, error) {
	codes := domain.PlaceholderCountryCodes()
	names := make([]string, 0, len(codes))
	for _, c := range codes {
		names = append(names, strings.ToLower(domain.PlaceholderCountryName(c)))
	}
	// A row re-crawled before this fixture ran may already carry a real
	// country with the placeholder still as its region.
	res := db.Exec(`UPDATE opportunities
		SET region = NULL, attributes = attributes - 'region', updated_at = now()
		WHERE lower(btrim(region)) IN ? AND upper(coalesce(country, '')) NOT IN ?`, names, codes)
	if res.Error != nil {
		return 0, res.Error
	}
	changed := int(res.RowsAffected)
	dominant := map[string]*string{} // source_id → its listings' usual country
	after := ""
	for {
		var rows []placeholderRow
		// Only the board's "Unspecified" pattern: no town, and no region
		// other than the country's own name (normalize.ExternalToVariant).
		if err := db.Raw(`SELECT canonical_id, country, source_id, city, region FROM opportunities
			WHERE canonical_id > ? AND upper(country) IN ?
			  AND (city IS NULL OR btrim(city) = '' OR lower(btrim(city)) IN ?)
			  AND (region IS NULL OR btrim(region) = '' OR lower(btrim(region)) IN ?)
			ORDER BY canonical_id LIMIT ?`, after, codes, names, names, batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		err := db.Transaction(func(tx *gorm.DB) error {
			for _, r := range rows {
				var country *string
				if r.SourceID != nil {
					cached, seen := dominant[*r.SourceID]
					if !seen {
						var cc []string
						if err := tx.Raw(`SELECT upper(country) FROM opportunities
							WHERE source_id = ? AND country IS NOT NULL AND btrim(country) <> '' AND upper(country) NOT IN ?
							GROUP BY upper(country) ORDER BY count(*) DESC, upper(country) LIMIT 1`,
							*r.SourceID, codes).Scan(&cc).Error; err != nil {
							return err
						}
						if len(cc) == 1 {
							cached = &cc[0]
						}
						dominant[*r.SourceID] = cached
					}
					country = cached
				}
				if country == nil {
					// No other country for this source: the listing may be
					// genuinely Andorran, so it is left alone.
					continue
				}
				name := domain.PlaceholderCountryName(r.Country)
				region, city := keepUnless(r.Region, name), keepUnless(r.City, name)
				patch := map[string]any{}
				drop := []string{}
				setOrDrop(patch, &drop, "country", country)
				setOrDrop(patch, &drop, "region", region)
				setOrDrop(patch, &drop, "city", city)
				if loc := locationText(city, region, country); loc != "" {
					patch["location_text"] = loc
				} else {
					drop = append(drop, "location_text")
				}
				if err := updateRow(tx, r.CanonicalID, `country = ?, region = ?, city = ?`, []any{country, region, city}, patch, drop); err != nil {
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

// fixBoardDefaultDeadlines clears deadlines that are a stamping board's
// expiry default: the day of the last crawl plus 30 days, on a listing posted
// before that day (normalize.IsBoardDefaultDeadline; every crawl rewrites
// the deadline, so the stored one dates from the last observation). It
// works in keyset batches so no statement holds many row locks on the live
// table.
func fixBoardDefaultDeadlines(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var ids []string
		if err := db.Raw(`SELECT canonical_id FROM opportunities
			WHERE canonical_id > ? AND `+boardDefaultDeadlineSQL+`
			ORDER BY canonical_id LIMIT ?`, after, boardHostsPattern(), batchSize).Scan(&ids).Error; err != nil {
			return changed, err
		}
		if len(ids) == 0 {
			return changed, nil
		}
		after = ids[len(ids)-1]
		res := db.Exec(`UPDATE opportunities
			SET deadline = NULL, attributes = attributes - 'deadline', updated_at = now()
			WHERE canonical_id IN ? AND `+boardDefaultDeadlineSQL, ids, boardHostsPattern())
		if res.Error != nil {
			return changed, res.Error
		}
		changed += int(res.RowsAffected)
	}
}

// boardHostsPattern matches the apply URLs of the boards that stamp a
// crawl-day + 30 deadline (domain.StampsBoardDefaultDeadline). The product
// database has no sources table, so the board is told by its URL.
func boardHostsPattern() string {
	hosts := domain.BoardDefaultDeadlineHosts()
	for i, h := range hosts {
		hosts[i] = regexp.QuoteMeta(h)
	}
	return `^https?://(www\.)?(` + strings.Join(hosts, "|") + `)(/|$)`
}

// boardDefaultDeadlineSQL matches a stored board-default deadline of one
// of those boards (its first argument is boardHostsPattern).
const boardDefaultDeadlineSQL = `deadline IS NOT NULL
	AND apply_url ~* ?
	AND posted_at < date_trunc('day', last_seen_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
	AND deadline >= date_trunc('day', last_seen_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' + interval '29 days 12 hours'
	AND deadline <  date_trunc('day', last_seen_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' + interval '31 days 12 hours'`

type categoryRow struct {
	CanonicalID string
	Kind        string
	Title       string
	Attributes  []byte
}

// fixCategories gives rows of every kind without categories the category
// their kind's taxonomy derives, as ingest now does
// (opportunity.ClassifyCategory). A listing no rule matches keeps no
// category (not "other"), so a later, better classifier still finds it.
func fixCategories(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var rows []categoryRow
		if err := db.Raw(`SELECT canonical_id, kind, title, attributes FROM opportunities
			WHERE canonical_id > ? AND attributes->'categories' IS NULL
			ORDER BY canonical_id LIMIT ?`, after, batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		err := db.Transaction(func(tx *gorm.DB) error {
			for _, r := range rows {
				var attrs map[string]any
				if len(r.Attributes) > 0 {
					if err := json.Unmarshal(r.Attributes, &attrs); err != nil {
						return fmt.Errorf("attributes of %s: %w", r.CanonicalID, err)
					}
				}
				category := opportunity.ClassifyCategory(r.Kind, opportunity.CategoryTexts(r.Kind, r.Title, attrs)...)
				if category == "" {
					continue
				}
				patch := map[string]any{"categories": []string{category}}
				if err := updateRow(tx, r.CanonicalID, "", nil, patch, nil); err != nil {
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

type labelRow struct {
	CanonicalID string
	Kind        string
	Categories  []byte
	HasSource   bool
}

// onlyCaseChanged reports whether mapping changed nothing but case and
// spacing ("Programming" → "programming"): no board label is lost then.
func onlyCaseChanged(labels []any, mapped []string) bool {
	if len(labels) != len(mapped) {
		return false
	}
	for i, l := range labels {
		s, _ := l.(string)
		if opportunity.CategorySlug(s) != mapped[i] {
			return false
		}
	}
	return true
}

// fixCategoryLabels maps stored category labels into the kind's taxonomy,
// keeping the originals under source_categories
// (opportunity.NormalizeCategory), as ingest now does: older ingest stored
// the board's labels verbatim ("Customer Support", "IT & Telecoms"), which
// split /api/categories into near-duplicate keys. Labels that fit no
// category are dropped; a row left with none loses the key, so
// fixCategories classifies its title.
func fixCategoryLabels(db *gorm.DB) (int, error) {
	changed, after := 0, ""
	for {
		var rows []labelRow
		if err := db.Raw(`SELECT canonical_id, kind, attributes->'categories' AS categories,
				(attributes->'source_categories') IS NOT NULL AS has_source FROM opportunities
			WHERE canonical_id > ? AND jsonb_typeof(attributes->'categories') = 'array'
			ORDER BY canonical_id LIMIT ?`, after, batchSize).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		err := db.Transaction(func(tx *gorm.DB) error {
			for _, r := range rows {
				var labels []any
				if err := json.Unmarshal(r.Categories, &labels); err != nil {
					return fmt.Errorf("categories of %s: %w", r.CanonicalID, err)
				}
				mapped, same := []string{}, true
				seen := map[string]bool{}
				for _, l := range labels {
					s, _ := l.(string)
					slug := opportunity.NormalizeCategory(r.Kind, s)
					if slug != s {
						same = false
					}
					if slug != "" && !seen[slug] {
						seen[slug] = true
						mapped = append(mapped, slug)
					}
				}
				if same && len(mapped) == len(labels) {
					continue
				}
				// Keep the original labels (unless an earlier run or ingest
				// already did) so the mapping is never irreversible.
				patch := map[string]any{}
				if !r.HasSource && !onlyCaseChanged(labels, mapped) {
					patch[opportunity.SourceCategoriesAttr] = labels
				}
				var err error
				if len(mapped) == 0 {
					err = updateRow(tx, r.CanonicalID, "", nil, patch, []string{"categories"})
				} else {
					patch["categories"] = mapped
					err = updateRow(tx, r.CanonicalID, "", nil, patch, nil)
				}
				if err != nil {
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

// updateRow sets the given columns (setCols is a "col = ?, ..." list with
// colArgs, or empty) and merges patch into attributes after removing the
// drop keys.
func updateRow(tx *gorm.DB, id, setCols string, colArgs []any, patch map[string]any, drop []string) error {
	rawPatch, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	if drop == nil {
		drop = []string{}
	}
	rawDrop, err := json.Marshal(drop)
	if err != nil {
		return err
	}
	if setCols != "" {
		setCols += ", "
	}
	args := append(append([]any{}, colArgs...), string(rawDrop), string(rawPatch), id)
	return tx.Exec(`UPDATE opportunities SET `+setCols+`
		attributes = (attributes - ARRAY(SELECT jsonb_array_elements_text(?::jsonb))) || ?::jsonb,
		updated_at = now()
		WHERE canonical_id = ?`, args...).Error
}

func keepUnless(v *string, name string) *string {
	if v == nil || strings.TrimSpace(*v) == "" || strings.EqualFold(strings.TrimSpace(*v), name) {
		return nil
	}
	return v
}

func setOrDrop(patch map[string]any, drop *[]string, key string, v *string) {
	if v == nil {
		*drop = append(*drop, key)
		return
	}
	patch[key] = *v
}

func locationText(parts ...*string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != nil && *p != "" {
			out = append(out, *p)
		}
	}
	return strings.Join(out, ", ")
}
