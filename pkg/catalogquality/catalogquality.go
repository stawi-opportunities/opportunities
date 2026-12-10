// Package catalogquality repairs, once and audited, catalog rows stored
// before the ingest cleaned four fields: a future posting date, an
// employment type in a board's own spelling, a remote flag on an on-site
// occupation, and a country code that is no country.
//
// Run is a setup-Job step of the matching service, which owns the
// opportunities table. Each change is a conditional update (the row still
// holds every value read) and an admin_audit_log row with the before and
// after values, under a savepoint inside one short transaction per batch. A
// repaired row no longer matches, so a second run changes nothing and
// audits nothing. The audit rows live in the product database's
// admin_audit_log (append-only, like the crawl database's).
package catalogquality

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/normalize"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

// Actor is the audit actor of the backfill.
const Actor = "system:catalog-quality-backfill"

// Audit actions, one per repair.
const (
	ActionPostedAt       = "opportunity.posted_at.clamp"
	ActionEmploymentType = "opportunity.employment_type.normalise"
	ActionRemote         = "opportunity.remote.clear"
	ActionCountry        = "opportunity.country.fix"
	// ActionCampaignDone marks a one-shot pass complete (resource
	// "catalog_quality_campaign", the campaign ID).
	ActionCampaignDone = "catalog_quality.campaign.complete"
)

// EmploymentTypeCampaign names the one-shot employment-type pass. Every
// row is read until a run finds nothing left to change (no change, no
// failed or skipped row): ingest stores the key since #401, so the pass is
// then marked done (an audit row) and later setup Jobs skip it. A new ID
// runs it again.
const EmploymentTypeCampaign = "employment-type-keys-2026-12"

// DefaultBatchSize bounds each read and each write transaction on the live
// table.
const DefaultBatchSize = 500

// Backfill runs the repairs on the product database.
type Backfill struct {
	// DB is the product database (opportunities and admin_audit_log).
	DB *gorm.DB
	// BatchSize bounds each batch; 0 is DefaultBatchSize.
	BatchSize int
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Report counts the rows each repair changed, and the rows whose write
// failed (left for the next run).
type Report struct {
	PostedAt       int `json:"posted_at"`
	EmploymentType int `json:"employment_type"`
	Remote         int `json:"remote"`
	Country        int `json:"country"`
	Failed         int `json:"failed"`
	// Skipped is the rows that changed between the read and the write (an
	// ingest meanwhile), left for the next run.
	Skipped int `json:"skipped"`
}

// tally counts, across the repairs of one run, the rows not repaired.
type tally struct{ failed, skipped int }

// Total is the number of rows changed.
func (r Report) Total() int { return r.PostedAt + r.EmploymentType + r.Remote + r.Country }

// change is one row's repair: a conditional update and its audit row.
type change struct {
	id, action, reason string
	// set is the "col = ?, ..." list with args (empty when only attributes
	// change); where holds the predicate (after canonical_id) that the row
	// still has every value read.
	set       string
	setArgs   []any
	where     string
	whereArgs []any
	patch     map[string]any
	drop      []string
	before    map[string]any
	after     map[string]any
}

// Run applies every repair. The repairs are independent: one that fails
// does not stop the others, and their errors are joined.
func (b *Backfill) Run(ctx context.Context) (Report, error) {
	var rep Report
	var t tally
	var errs []error
	for _, r := range []struct {
		name  string
		count *int
		run   func(context.Context, *tally) (int, error)
	}{
		{"posted_at", &rep.PostedAt, b.fixPostedAt},
		{"employment_type", &rep.EmploymentType, b.fixEmploymentType},
		{"remote", &rep.Remote, b.fixRemote},
		{"country", &rep.Country, b.fixCountry},
	} {
		n, err := r.run(ctx, &t)
		*r.count = n
		if err != nil {
			errs = append(errs, fmt.Errorf("catalog quality: %s: %w", r.name, err))
		}
	}
	rep.Failed, rep.Skipped = t.failed, t.skipped
	return rep, errors.Join(errs...)
}

func (b *Backfill) batch() int {
	if b.BatchSize > 0 {
		return b.BatchSize
	}
	return DefaultBatchSize
}

func (b *Backfill) now() time.Time {
	if b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

// scan reads the candidates of one repair in keyset batches (canonical_id
// order) and applies the changes plan returns for each batch.
func scan[T any](ctx context.Context, b *Backfill, t *tally, query string, args []any,
	id func(T) string, plan func(T) *change,
) (int, error) {
	db := b.DB.WithContext(ctx)
	changed, after := 0, ""
	for {
		var rows []T
		q := append(append([]any{after}, args...), b.batch())
		if err := db.Raw(query, q...).Scan(&rows).Error; err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = id(rows[len(rows)-1])
		var changes []*change
		for _, r := range rows {
			if c := plan(r); c != nil {
				changes = append(changes, c)
			}
		}
		n, bad, skipped, err := apply(ctx, db, changes)
		changed += n
		t.failed += bad
		t.skipped += skipped
		if err != nil {
			return changed, err
		}
	}
}

// writeChunk bounds the rows (savepoints) one write transaction holds, so
// a transaction stays within Postgres's per-backend subtransaction cache.
const writeChunk = 50

// apply writes changes, each with its audit row under its own savepoint, in
// short transactions of at most writeChunk rows. A row whose value changed
// since it was read (an ingest meanwhile) is skipped; a row whose write
// fails is rolled back to its savepoint, logged and counted. The next run
// sees both again.
func apply(ctx context.Context, db *gorm.DB, changes []*change) (applied, failed, skipped int, err error) {
	for start := 0; start < len(changes); start += writeChunk {
		chunk := changes[start:min(start+writeChunk, len(changes))]
		var a, f, sk int
		err = db.Transaction(func(tx *gorm.DB) error {
			a, f, sk = 0, 0, 0
			for _, c := range chunk {
				if err := tx.SavePoint("catalog_quality_row").Error; err != nil {
					return err
				}
				ok, err := applyOne(tx, c)
				if err != nil {
					if rbErr := tx.RollbackTo("catalog_quality_row").Error; rbErr != nil {
						return errors.Join(err, rbErr)
					}
					util.Log(ctx).WithError(err).WithField("canonical_id", c.id).WithField("action", c.action).
						Warn("catalog quality: row not repaired; left for the next run")
					f++
					continue
				}
				if !ok {
					util.Log(ctx).WithField("canonical_id", c.id).WithField("action", c.action).
						Debug("catalog quality: row changed since read; left for the next run")
					sk++
					continue
				}
				a++
			}
			return nil
		})
		if err != nil {
			return applied, failed, skipped, err
		}
		applied, failed, skipped = applied+a, failed+f, skipped+sk
	}
	return applied, failed, skipped, nil
}

// applyOne writes one change and its audit row.
func applyOne(tx *gorm.DB, c *change) (bool, error) {
	ok, err := update(tx, c)
	if err != nil || !ok {
		return false, err
	}
	entry, err := adminaudit.NewEntry(adminaudit.Change{
		ActorID: Actor, Action: c.action, ResourceType: "opportunity", ResourceID: c.id,
		Before: c.before, After: c.after, Reason: c.reason,
	})
	if err != nil {
		return false, err
	}
	if err := adminaudit.RecordTx(tx, entry); err != nil {
		return false, err
	}
	return true, nil
}

// update applies c's column changes and merges its attribute patch (after
// removing its drop keys), if the row still holds the values read.
func update(tx *gorm.DB, c *change) (bool, error) {
	patch := c.patch
	if patch == nil {
		patch = map[string]any{}
	}
	rawPatch, err := json.Marshal(patch)
	if err != nil {
		return false, err
	}
	drop := c.drop
	if drop == nil {
		drop = []string{}
	}
	rawDrop, err := json.Marshal(drop)
	if err != nil {
		return false, err
	}
	set := ""
	if c.set != "" {
		set = c.set + ", "
	}
	args := append(append([]any{}, c.setArgs...), string(rawDrop), string(rawPatch), c.id)
	args = append(args, c.whereArgs...)
	res := tx.Exec(`UPDATE opportunities SET `+set+`
		attributes = (COALESCE(attributes, '{}'::jsonb) - ARRAY(SELECT jsonb_array_elements_text(?::jsonb))) || ?::jsonb,
		updated_at = now()
		WHERE canonical_id = ? AND `+c.where, args...)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

type postedRow struct {
	CanonicalID string
	PostedAt    time.Time
	FirstSeenAt time.Time
	AttrPosted  *string
}

// fixPostedAt replaces a future posting date with the listing's first
// sighting (now when that is itself ahead): the date it was first read,
// the bound the ingest now applies (normalize.ClampPostedAt).
func (b *Backfill) fixPostedAt(ctx context.Context, t *tally) (int, error) {
	now := b.now()
	return scan(ctx, b, t, `SELECT canonical_id, posted_at, first_seen_at, attributes->>'posted_at' AS attr_posted
		FROM opportunities
		WHERE canonical_id > ? AND posted_at > ?
		ORDER BY canonical_id LIMIT ?`, []any{now},
		func(r postedRow) string { return r.CanonicalID },
		func(r postedRow) *change {
			readAt := now
			if !r.FirstSeenAt.IsZero() && r.FirstSeenAt.Before(now) {
				readAt = r.FirstSeenAt.UTC()
			}
			to, clamped := normalize.ClampPostedAt(&r.PostedAt, readAt)
			if !clamped {
				return nil
			}
			c := &change{
				id: r.CanonicalID, action: ActionPostedAt,
				reason: fmt.Sprintf("posted_at %s is in the future; replaced by the first sighting %s",
					r.PostedAt.UTC().Format(time.RFC3339), to.Format(time.RFC3339)),
				set: "posted_at = ?", setArgs: []any{*to},
				where: "posted_at = ? AND attributes->>'posted_at' IS NOT DISTINCT FROM ?", whereArgs: []any{r.PostedAt, r.AttrPosted},
				before: map[string]any{"posted_at": r.PostedAt.UTC(), "attributes.posted_at": deref(r.AttrPosted)},
				after:  map[string]any{"posted_at": *to, "attributes.posted_at": deref(r.AttrPosted)},
			}
			// The attribute is corrected where the row has one; none is added.
			if r.AttrPosted != nil {
				c.patch = map[string]any{"posted_at": to.Format(time.RFC3339)}
				c.after["attributes.posted_at"] = to.Format(time.RFC3339)
			}
			return c
		})
}

type employmentRow struct {
	CanonicalID    string
	EmploymentType *string
	AttrEmployment *string
}

// fixEmploymentType stores the employment type, column and attribute, as
// its key (domain.NormalizeEmploymentType), as ingest now does. Rows
// already holding a known key are not read, and the pass runs until one
// run completes it (EmploymentTypeCampaign).
func (b *Backfill) fixEmploymentType(ctx context.Context, t *tally) (int, error) {
	done, err := b.campaignDone(ctx, EmploymentTypeCampaign)
	if err != nil || done {
		return 0, err
	}
	before := *t
	n, err := b.scanEmploymentType(ctx, t)
	// Done only after a run that found nothing left to change: the first
	// run repairs, the next clean one closes the pass. A row written in a
	// board's spelling meanwhile (an older crawler or worker still rolling
	// out) is then caught by a run before the marker.
	if err != nil || n > 0 || *t != before {
		return n, err
	}
	return n, b.markCampaignDone(ctx, EmploymentTypeCampaign)
}

// campaignDone reports whether a one-shot pass has completed.
func (b *Backfill) campaignDone(ctx context.Context, id string) (bool, error) {
	var n int64
	err := b.DB.WithContext(ctx).Model(&adminaudit.Entry{}).
		Where("actor_id = ? AND action = ? AND resource_type = ? AND resource_id = ?",
			Actor, ActionCampaignDone, "catalog_quality_campaign", id).
		Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("campaign %s: %w", id, err)
	}
	return n > 0, nil
}

// markCampaignDone records that a one-shot pass found nothing left to change.
func (b *Backfill) markCampaignDone(ctx context.Context, id string) error {
	entry, err := adminaudit.NewEntry(adminaudit.Change{
		ActorID: Actor, Action: ActionCampaignDone, ResourceType: "catalog_quality_campaign", ResourceID: id,
		Reason: "one-shot pass found nothing left to change; later runs skip it",
	})
	if err != nil {
		return err
	}
	if err := adminaudit.RecordTx(b.DB.WithContext(ctx), entry); err != nil {
		return fmt.Errorf("campaign %s: mark done: %w", id, err)
	}
	return nil
}

func (b *Backfill) scanEmploymentType(ctx context.Context, t *tally) (int, error) {
	keys := domain.EmploymentTypeKeys()
	return scan(ctx, b, t, `SELECT canonical_id, employment_type, attributes->>'employment_type' AS attr_employment
		FROM opportunities
		WHERE canonical_id > ?
		  AND ((employment_type <> '' AND employment_type NOT IN ?)
		    OR (attributes->>'employment_type' <> '' AND attributes->>'employment_type' NOT IN ?))
		ORDER BY canonical_id LIMIT ?`, []any{keys, keys},
		func(r employmentRow) string { return r.CanonicalID },
		func(r employmentRow) *change {
			col, attr := raw(r.EmploymentType), raw(r.AttrEmployment)
			newCol, newAttr := domain.NormalizeEmploymentType(col), domain.NormalizeEmploymentType(attr)
			if newCol == col && newAttr == attr {
				return nil
			}
			c := &change{
				id: r.CanonicalID, action: ActionEmploymentType,
				reason:    fmt.Sprintf("employment type %q stored as its key %q", firstNonEmpty(col, attr), firstNonEmpty(newCol, newAttr)),
				where:     "employment_type IS NOT DISTINCT FROM ? AND attributes->>'employment_type' IS NOT DISTINCT FROM ?",
				whereArgs: []any{r.EmploymentType, r.AttrEmployment},
				before:    map[string]any{"employment_type": col, "attributes.employment_type": attr},
				after:     map[string]any{"employment_type": newCol, "attributes.employment_type": newAttr},
			}
			if newCol != col {
				c.set, c.setArgs = "employment_type = NULLIF(?, '')", []any{newCol}
			}
			if newAttr != attr {
				c.patch = map[string]any{"employment_type": newAttr}
			}
			return c
		})
}

type remoteRow struct {
	CanonicalID  string
	Kind         string
	Title        string
	Remote       bool
	GeoScope     *string
	RemoteType   *string
	AttrGeo      *string
	Occupation   *string
	LocationText *string
}

// fixRemote clears a remote flag on a job in an on-site occupation whose
// title and location text do not say it is remote
// (opportunity.RemoteImplausible, opportunity.ExplicitRemote), as ingest
// now does: the remote column, a "remote" remote_type and a "remote"
// geo_scope (column and attribute). Listings whose title or location text
// names remote work are not read.
func (b *Backfill) fixRemote(ctx context.Context, t *tally) (int, error) {
	return scan(ctx, b, t, `SELECT canonical_id, kind, title, remote, geo_scope,
			attributes->>'remote_type' AS remote_type, attributes->>'geo_scope' AS attr_geo,
			attributes->>'occupation' AS occupation, attributes->>'location_text' AS location_text
		FROM opportunities
		WHERE canonical_id > ? AND kind = 'job'
		  AND (remote OR geo_scope = 'remote' OR attributes->>'remote_type' = 'remote' OR attributes->>'geo_scope' = 'remote')
		  AND title !~* '(remote|wfh|from[ -]*home|home[ -]*based)'
		  AND COALESCE(attributes->>'location_text', '') !~* '(remote|wfh|from[ -]*home|home[ -]*based)'
		ORDER BY canonical_id LIMIT ?`, nil,
		func(r remoteRow) string { return r.CanonicalID },
		func(r remoteRow) *change {
			attrs := map[string]any{}
			if r.Occupation != nil {
				attrs["occupation"] = *r.Occupation
			}
			if opportunity.ExplicitRemote(raw(r.LocationText)) || !opportunity.RemoteImplausible(r.Kind, r.Title, attrs) {
				return nil
			}
			geo, rt, attrGeo := raw(r.GeoScope), raw(r.RemoteType), raw(r.AttrGeo)
			newGeo, newRT, newAttrGeo := geo, rt, attrGeo
			if strings.EqualFold(geo, "remote") {
				newGeo = ""
			}
			if strings.EqualFold(rt, "remote") {
				newRT = ""
			}
			c := &change{
				id: r.CanonicalID, action: ActionRemote,
				reason: fmt.Sprintf("%q is an on-site occupation and neither its title nor its location says remote; remote flag cleared", r.Title),
				set:    "remote = false, geo_scope = NULLIF(?, '')", setArgs: []any{newGeo},
				where: `title = ? AND remote = ? AND geo_scope IS NOT DISTINCT FROM ?
					AND attributes->>'remote_type' IS NOT DISTINCT FROM ? AND attributes->>'geo_scope' IS NOT DISTINCT FROM ?
					AND attributes->>'occupation' IS NOT DISTINCT FROM ? AND attributes->>'location_text' IS NOT DISTINCT FROM ?`,
				whereArgs: []any{r.Title, r.Remote, r.GeoScope, r.RemoteType, r.AttrGeo, r.Occupation, r.LocationText},
				patch:     map[string]any{},
			}
			if newRT != rt {
				c.patch["remote_type"] = newRT
			}
			if strings.EqualFold(attrGeo, "remote") {
				newAttrGeo = ""
				c.drop = []string{"geo_scope"}
			}
			c.before = map[string]any{"remote": r.Remote, "geo_scope": geo, "attributes.remote_type": rt, "attributes.geo_scope": attrGeo}
			c.after = map[string]any{"remote": false, "geo_scope": newGeo, "attributes.remote_type": newRT, "attributes.geo_scope": newAttrGeo}
			return c
		})
}

type countryRow struct {
	CanonicalID  string
	Country      string
	AttrCountry  *string
	City         *string
	Region       *string
	LocationText *string
}

// fixCountry replaces a two-letter country that is not a stored ISO
// 3166-1 code with the code it stands for ("UK", "uk" → GB), else the one
// the listing's city, region or location text names, else clears it (the
// exceptionally reserved "AC", an unassigned "XX"), as ingest now does
// (normalize.ResolveCountry). Country names and other forms are
// catalogfix's.
func (b *Backfill) fixCountry(ctx context.Context, t *tally) (int, error) {
	return scan(ctx, b, t, `SELECT canonical_id, country, attributes->>'country' AS attr_country, city, region,
			attributes->>'location_text' AS location_text
		FROM opportunities
		WHERE canonical_id > ? AND length(btrim(country)) = 2 AND country NOT IN ?
		ORDER BY canonical_id LIMIT ?`, []any{locale.ValidCountryCodes()},
		func(r countryRow) string { return r.CanonicalID },
		func(r countryRow) *change {
			anchor := &domain.Location{Country: r.Country, City: deref(r.City), Region: deref(r.Region)}
			// A valid code the attribute still holds is evidence too.
			code := normalize.ResolveCountry(anchor, deref(r.LocationText), deref(r.AttrCountry))
			if code == r.Country {
				return nil
			}
			c := &change{
				id: r.CanonicalID, action: ActionCountry,
				set: "country = NULLIF(?, '')", setArgs: []any{code},
				where: `country = ? AND attributes->>'country' IS NOT DISTINCT FROM ? AND city IS NOT DISTINCT FROM ?
					AND region IS NOT DISTINCT FROM ? AND attributes->>'location_text' IS NOT DISTINCT FROM ?`,
				whereArgs: []any{r.Country, r.AttrCountry, r.City, r.Region, r.LocationText},
				before:    map[string]any{"country": r.Country, "attributes.country": raw(r.AttrCountry)},
				after:     map[string]any{"country": code, "attributes.country": code},
			}
			if code != "" {
				c.reason = fmt.Sprintf("country %q is not a stored ISO 3166-1 code; %q", r.Country, code)
				c.patch = map[string]any{"country": code}
			} else {
				c.reason = fmt.Sprintf("country %q is not an ISO 3166-1 country and the location names none; cleared", r.Country)
				c.drop = []string{"country"}
			}
			return c
		})
}

func deref(s *string) string { return strings.TrimSpace(raw(s)) }

func raw(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
