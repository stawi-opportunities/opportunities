// Package catalogquality repairs, once and audited, catalog rows stored
// before the ingest cleaned four fields: a future posting date, an
// employment type in a board's own spelling, a remote flag on an on-site
// occupation, and a country code that is no country.
//
// Run is a setup-Job step of the matching service, which owns the
// opportunities table. Each change is a conditional update (the row still
// holds the value read) and an admin_audit_log row with the before and after
// values, in one short transaction per batch. A repaired row no longer
// matches, so a second run changes nothing and audits nothing.
package catalogquality

import (
	"context"
	"encoding/json"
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
)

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

// Report counts the rows each repair changed.
type Report struct {
	PostedAt       int `json:"posted_at"`
	EmploymentType int `json:"employment_type"`
	Remote         int `json:"remote"`
	Country        int `json:"country"`
}

// Total is the number of rows changed.
func (r Report) Total() int { return r.PostedAt + r.EmploymentType + r.Remote + r.Country }

// change is one row's repair: a conditional update and its audit row.
type change struct {
	id, action, reason string
	// set is the "col = ?, ..." list with args; where holds the predicate
	// (after canonical_id) that the row still has the value read.
	set       string
	setArgs   []any
	where     string
	whereArgs []any
	patch     map[string]any
	drop      []string
	before    map[string]any
	after     map[string]any
}

// Run applies every repair.
func (b *Backfill) Run(ctx context.Context) (Report, error) {
	var rep Report
	var err error
	if rep.PostedAt, err = b.fixPostedAt(ctx); err != nil {
		return rep, fmt.Errorf("catalog quality: posted_at: %w", err)
	}
	if rep.EmploymentType, err = b.fixEmploymentType(ctx); err != nil {
		return rep, fmt.Errorf("catalog quality: employment_type: %w", err)
	}
	if rep.Remote, err = b.fixRemote(ctx); err != nil {
		return rep, fmt.Errorf("catalog quality: remote: %w", err)
	}
	if rep.Country, err = b.fixCountry(ctx); err != nil {
		return rep, fmt.Errorf("catalog quality: country: %w", err)
	}
	return rep, nil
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
func scan[T any](ctx context.Context, b *Backfill, query string, args []any, id func(T) string, plan func(T) *change) (int, error) {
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
		n, err := apply(ctx, db, changes)
		changed += n
		if err != nil {
			return changed, err
		}
	}
}

// apply writes one batch of changes, each with its audit row, in one
// transaction. A row whose value changed since it was read (an ingest
// meanwhile) is skipped; the next run sees it again.
func apply(ctx context.Context, db *gorm.DB, changes []*change) (int, error) {
	if len(changes) == 0 {
		return 0, nil
	}
	applied := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		applied = 0
		for _, c := range changes {
			ok, err := update(tx, c)
			if err != nil {
				return fmt.Errorf("update %s: %w", c.id, err)
			}
			if !ok {
				util.Log(ctx).WithField("canonical_id", c.id).WithField("action", c.action).
					Debug("catalog quality: row changed since read; left for the next run")
				continue
			}
			entry, err := adminaudit.NewEntry(adminaudit.Change{
				ActorID: Actor, Action: c.action, ResourceType: "opportunity", ResourceID: c.id,
				Before: c.before, After: c.after, Reason: c.reason,
			})
			if err != nil {
				return err
			}
			if err := adminaudit.RecordTx(tx, entry); err != nil {
				return err
			}
			applied++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return applied, nil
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
	args := append(append([]any{}, c.setArgs...), string(rawDrop), string(rawPatch), c.id)
	args = append(args, c.whereArgs...)
	res := tx.Exec(`UPDATE opportunities SET `+c.set+`,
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
	FirstSeenAt *time.Time
}

// fixPostedAt replaces a future posting date with the listing's first
// sighting (no later than now): the date it was first read, the bound the
// ingest now applies (normalize.ClampPostedAt).
func (b *Backfill) fixPostedAt(ctx context.Context) (int, error) {
	now := b.now()
	return scan(ctx, b, `SELECT canonical_id, posted_at, first_seen_at FROM opportunities
		WHERE canonical_id > ? AND posted_at > ?
		ORDER BY canonical_id LIMIT ?`, []any{now},
		func(r postedRow) string { return r.CanonicalID },
		func(r postedRow) *change {
			readAt := now
			if r.FirstSeenAt != nil && !r.FirstSeenAt.IsZero() && r.FirstSeenAt.Before(now) {
				readAt = r.FirstSeenAt.UTC()
			}
			to, clamped := normalize.ClampPostedAt(&r.PostedAt, readAt)
			if !clamped {
				return nil
			}
			return &change{
				id: r.CanonicalID, action: ActionPostedAt,
				reason: fmt.Sprintf("posted_at %s is in the future; replaced by the first sighting %s",
					r.PostedAt.UTC().Format(time.RFC3339), to.Format(time.RFC3339)),
				set: "posted_at = ?", setArgs: []any{*to},
				where: "posted_at = ?", whereArgs: []any{r.PostedAt},
				patch:  map[string]any{"posted_at": to.Format(time.RFC3339)},
				before: map[string]any{"posted_at": r.PostedAt.UTC()},
				after:  map[string]any{"posted_at": *to},
			}
		})
}

type employmentRow struct {
	CanonicalID    string
	EmploymentType *string
	AttrEmployment *string
}

// fixEmploymentType stores the employment type, column and attribute, as
// its key (domain.NormalizeEmploymentType), as ingest now does.
func (b *Backfill) fixEmploymentType(ctx context.Context) (int, error) {
	return scan(ctx, b, `SELECT canonical_id, employment_type, attributes->>'employment_type' AS attr_employment
		FROM opportunities
		WHERE canonical_id > ? AND (COALESCE(employment_type, '') <> '' OR COALESCE(attributes->>'employment_type', '') <> '')
		ORDER BY canonical_id LIMIT ?`, nil,
		func(r employmentRow) string { return r.CanonicalID },
		func(r employmentRow) *change {
			col, attr := deref(r.EmploymentType), deref(r.AttrEmployment)
			newCol, newAttr := domain.NormalizeEmploymentType(col), domain.NormalizeEmploymentType(attr)
			if newCol == col && newAttr == attr {
				return nil
			}
			c := &change{
				id: r.CanonicalID, action: ActionEmploymentType,
				reason: fmt.Sprintf("employment type %q stored as its key %q", firstNonEmpty(col, attr), firstNonEmpty(newCol, newAttr)),
				set:    "employment_type = NULLIF(?, '')", setArgs: []any{newCol},
				where: "employment_type IS NOT DISTINCT FROM ?", whereArgs: []any{r.EmploymentType},
				before: map[string]any{"employment_type": col, "attributes.employment_type": attr},
				after:  map[string]any{"employment_type": newCol, "attributes.employment_type": newAttr},
			}
			if newAttr != attr {
				c.patch = map[string]any{"employment_type": newAttr}
			}
			return c
		})
}

type remoteRow struct {
	CanonicalID string
	Kind        string
	Title       string
	Remote      bool
	GeoScope    *string
	RemoteType  *string
	AttrGeo     *string
	Occupation  *string
}

// fixRemote clears a remote flag on a job in an on-site occupation whose
// title does not say it is remote (opportunity.RemoteImplausible), as
// ingest now does: the remote column, a "remote" remote_type and a
// "remote" geo_scope. Every other remote listing is left alone.
func (b *Backfill) fixRemote(ctx context.Context) (int, error) {
	return scan(ctx, b, `SELECT canonical_id, kind, title, remote, geo_scope,
			attributes->>'remote_type' AS remote_type, attributes->>'geo_scope' AS attr_geo,
			attributes->>'occupation' AS occupation
		FROM opportunities
		WHERE canonical_id > ? AND kind = 'job'
		  AND (remote OR geo_scope = 'remote' OR attributes->>'remote_type' = 'remote' OR attributes->>'geo_scope' = 'remote')
		ORDER BY canonical_id LIMIT ?`, nil,
		func(r remoteRow) string { return r.CanonicalID },
		func(r remoteRow) *change {
			attrs := map[string]any{}
			if r.Occupation != nil {
				attrs["occupation"] = *r.Occupation
			}
			if !opportunity.RemoteImplausible(r.Kind, r.Title, attrs) {
				return nil
			}
			geo := deref(r.GeoScope)
			newGeo := geo
			if strings.EqualFold(geo, "remote") {
				newGeo = ""
			}
			c := &change{
				id: r.CanonicalID, action: ActionRemote,
				reason: fmt.Sprintf("%q is an on-site occupation and its title does not say remote; remote flag cleared", r.Title),
				set:    "remote = false, geo_scope = NULLIF(?, '')", setArgs: []any{newGeo},
				where: "title = ? AND remote = ? AND geo_scope IS NOT DISTINCT FROM ?", whereArgs: []any{r.Title, r.Remote, r.GeoScope},
				patch:  map[string]any{},
				before: map[string]any{"remote": r.Remote, "geo_scope": geo, "attributes.remote_type": deref(r.RemoteType)},
				after:  map[string]any{"remote": false, "geo_scope": newGeo, "attributes.remote_type": deref(r.RemoteType)},
			}
			if strings.EqualFold(deref(r.RemoteType), "remote") {
				c.patch["remote_type"] = ""
				c.after["attributes.remote_type"] = ""
			}
			if strings.EqualFold(deref(r.AttrGeo), "remote") {
				c.drop = []string{"geo_scope"}
			}
			return c
		})
}

type countryRow struct {
	CanonicalID  string
	Country      string
	City         *string
	Region       *string
	LocationText *string
}

// fixCountry replaces a two-letter country that is no country (the
// exceptionally reserved "AC", an unassigned "XX") with the one the
// listing's city, region or location text names, else clears it, as ingest
// now does (locale.CountryCode). Country names and other forms are
// catalogfix's.
func (b *Backfill) fixCountry(ctx context.Context) (int, error) {
	return scan(ctx, b, `SELECT canonical_id, country, city, region, attributes->>'location_text' AS location_text
		FROM opportunities
		WHERE canonical_id > ? AND length(btrim(country)) = 2 AND upper(btrim(country)) NOT IN ?
		ORDER BY canonical_id LIMIT ?`, []any{locale.ValidCountryCodes()},
		func(r countryRow) string { return r.CanonicalID },
		func(r countryRow) *change {
			anchor := &domain.Location{City: deref(r.City), Region: deref(r.Region)}
			code := normalize.ResolveCountry(anchor, deref(r.LocationText), "")
			c := &change{
				id: r.CanonicalID, action: ActionCountry,
				set: "country = NULLIF(?, '')", setArgs: []any{code},
				where: "country = ?", whereArgs: []any{r.Country},
				before: map[string]any{"country": r.Country},
				after:  map[string]any{"country": code},
			}
			if code != "" {
				c.reason = fmt.Sprintf("country %q is not an ISO 3166-1 country; %q from the listing's location", r.Country, code)
				c.patch = map[string]any{"country": code}
			} else {
				c.reason = fmt.Sprintf("country %q is not an ISO 3166-1 country and the location names none; cleared", r.Country)
				c.drop = []string{"country"}
			}
			return c
		})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
