package catalogfix

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/publish"
)

// AdScriptsFixture names the ad-script cleanup in the repair log. A change
// to what publish.StripAdScripts removes takes a new version, so rows the
// old rule cleaned are looked at again.
const AdScriptsFixture = "description-ad-scripts/v1"

// adScriptHint is a cheap SQL prefilter for rows that may hold an ad or
// tracking fragment; publish.StripAdScripts decides what actually changes.
const adScriptHint = `adsbygoogle|dataLayer|gtag\(|googletag\.|fbq\(|fbevents|<ins[^>]*>\s*</ins|<img[^>]*(facebook\.com/tr|google-analytics\.com/|googleadservices\.com/|doubleclick\.net/|analytics\.twitter\.com/|px\.ads\.linkedin\.com/)`

type adScriptRow struct {
	CanonicalID     string
	Description     *string
	DescriptionRaw  *string
	HowToApply      *string
	AttrDescription *string
}

// adColumn is one text column of a row the cleanup may change.
type adColumn struct {
	name string
	val  *string
}

// columnAudit is the audit view of one column: its size and digest, not
// the text itself (descriptions are long, and how_to_apply is paywalled).
type columnAudit struct {
	Length int    `json:"length"`
	SHA256 string `json:"sha256"`
}

func auditOf(s string) columnAudit {
	sum := sha256.Sum256([]byte(s))
	return columnAudit{Length: len(s), SHA256: hex.EncodeToString(sum[:8])}
}

// StripAdScripts removes the ad, analytics and tracking script fragments
// (publish.StripAdScripts) older ingest stored in listings: the public
// description, the text held back for the how-to-apply peel
// (description_raw), the paywalled instructions and the description copy in
// attributes. Ingest strips them now. Every row, live or not, is cleaned
// once and recorded in the repair log (AdScriptsFixture) in the same
// transaction; it returns how many rows changed.
func StripAdScripts(ctx context.Context, db *gorm.DB) (int, error) {
	db = db.WithContext(ctx)
	changed, after := 0, ""
	for {
		var rows []adScriptRow
		if err := db.Raw(`SELECT canonical_id, description, description_raw, how_to_apply,
				CASE WHEN jsonb_typeof(attributes->'description') = 'string' THEN attributes->>'description' END AS attr_description
			FROM opportunities o
			WHERE canonical_id > ?
			  AND (description ~ ? OR description_raw ~ ? OR how_to_apply ~ ? OR attributes->>'description' ~ ?)
			  AND NOT EXISTS (SELECT 1 FROM catalog_repairs r WHERE r.fixture = ? AND r.canonical_id = o.canonical_id)
			ORDER BY canonical_id LIMIT ?`,
			after, adScriptHint, adScriptHint, adScriptHint, adScriptHint, AdScriptsFixture, batchSize).Scan(&rows).Error; err != nil {
			return changed, fmt.Errorf("catalogfix: ad scripts: read: %w", err)
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		for _, r := range rows {
			// One transaction per row: the claim commits only with its change,
			// and a row rewritten since it was read (errRowChanged) is left to
			// the next run without undoing the others.
			var ok bool
			err := db.Transaction(func(tx *gorm.DB) error {
				var err error
				ok, err = stripAdScriptsRow(tx, r)
				return err
			})
			switch {
			case errors.Is(err, errRowChanged):
				continue
			case err != nil:
				return changed, fmt.Errorf("catalogfix: ad scripts: %w", err)
			case ok:
				changed++
			}
		}
	}
}

// errRowChanged rolls back a cleanup whose row changed after it was read.
var errRowChanged = errors.New("row changed since read")

// stripAdScriptsRow cleans one row and reports whether it changed.
func stripAdScriptsRow(tx *gorm.DB, r adScriptRow) (bool, error) {
	cols := []adColumn{
		{"description", r.Description}, {"description_raw", r.DescriptionRaw},
		{"how_to_apply", r.HowToApply}, {"attributes.description", r.AttrDescription},
	}
	cleaned := map[string]string{}
	before := map[string]columnAudit{}
	after := map[string]columnAudit{}
	var removed []string
	seen := map[string]bool{}
	for _, c := range cols {
		if c.val == nil {
			continue
		}
		if publish.StripAdScripts(*c.val) == *c.val {
			continue
		}
		// What is stored is the sanitiser's output for the stripped text,
		// never the bare strip (publish.CleanStoredHTML).
		out := publish.CleanStoredHTML(*c.val)
		if c.name == "description_raw" && strings.TrimSpace(out) == "" {
			// Held text that was nothing but script: clearing it would leave
			// the listing's placeholder with nothing to peel. It is private
			// (never served), so it stays for the peel to settle.
			continue
		}
		cleaned[c.name] = out
		before[c.name], after[c.name] = auditOf(*c.val), auditOf(out)
		for _, f := range publish.AdScriptFragments(*c.val) {
			if !seen[f] && len(removed) < 10 {
				seen[f] = true
				removed = append(removed, f)
			}
		}
	}
	if len(cleaned) == 0 {
		return false, nil
	}
	won, err := Claim(tx, Repair{
		Fixture: AdScriptsFixture, CanonicalID: r.CanonicalID, Action: "strip_ad_scripts",
		Before: map[string]any{"columns": before, "removed": removed},
		After:  map[string]any{"columns": after},
		Reason: "ad, analytics or tracking script text stored in the listing body",
	})
	if err != nil || !won {
		return false, err
	}
	set := map[string]any{}
	for _, name := range []string{"description", "description_raw", "how_to_apply"} {
		if v, ok := cleaned[name]; ok {
			set[name] = gorm.Expr("NULLIF(?, '')", v)
		}
	}
	if v, ok := cleaned["attributes.description"]; ok {
		set["attributes"] = gorm.Expr(`jsonb_set(attributes, '{description}', to_jsonb(?::text))`, v)
	}
	set["updated_at"] = gorm.Expr("now()")
	// Compare-and-set on the values read: a crawl that rewrote the row in
	// between wins, and the row is looked at again next run.
	q := tx.Table("opportunities").Where("canonical_id = ?", r.CanonicalID)
	for _, c := range cols {
		if _, ok := cleaned[c.name]; !ok {
			continue
		}
		if c.name == "attributes.description" {
			q = q.Where("jsonb_typeof(attributes->'description') = 'string' AND attributes->>'description' = ?", *c.val)
		} else {
			q = q.Where(c.name+" = ?", *c.val)
		}
	}
	res := q.Updates(set)
	if res.Error != nil {
		return false, fmt.Errorf("update %s: %w", r.CanonicalID, res.Error)
	}
	if res.RowsAffected != 1 {
		return false, errRowChanged
	}
	return true, nil
}
