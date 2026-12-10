//go:build integration

package catalogfix_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type dupRow struct {
	id, source, title, issuer, country, city, location string
	firstSeen                                          time.Time
	hidden                                             bool
}

func seedDuplicates(t *testing.T, ctx context.Context, db *sql.DB, rows []dupRow) {
	t.Helper()
	for _, r := range rows {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, source_id, title, issuing_entity, country, city, apply_url,
			 first_seen_at, last_seen_at, attributes, hidden)
			VALUES ($1::text, 'slug-'||$1::text, 'job', $2::text, $3, NULLIF($4,''), NULLIF($5,''), NULLIF($6,''), 'https://x.test/'||$1::text,
			 $7, $7, jsonb_build_object('location_text', $8::text), $9)`,
			r.id, r.source, r.title, r.issuer, r.country, r.city, r.firstSeen, r.location, r.hidden)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO opportunity_sources (canonical_id, source_id, external_id, apply_url, first_seen_at, last_seen_at, active)
			VALUES ($1::text, $2::text, 'ext-'||$1::text, 'https://x.test/'||$1::text, $3, $3, true)`, r.id, r.source, r.firstSeen)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO opportunity_identities (hard_key, canonical_id) VALUES ('hk-'||$1::text, $1::text)`, r.id)
		require.NoError(t, err)
	}
}

func TestMergeDuplicateListings(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	day := func(d int) time.Time { return time.Date(2026, 12, d, 6, 0, 0, 0, time.UTC) }
	seedDuplicates(t, ctx, db, []dupRow{
		// Victory Farms: three boards, three title formats, one town-less.
		{id: "vf-1", source: "myjobmag", title: "Fleet Team Lead", issuer: "Victory Farms", country: "KE", city: "Nairobi", location: "Nairobi", firstSeen: day(3)},
		{id: "vf-2", source: "vfsite", title: "Fleet Team Lead at Victory Farms", issuer: "Victory Farms", country: "KE", city: "Nairobi", location: "Nairobi", firstSeen: day(4)},
		{id: "vf-3", source: "mabumbe", title: "Fleet Team Lead Job Victory Farms", issuer: "Victory Farms", country: "KE", location: "Kenya", firstSeen: day(4)},
		// Mikano: one board, truncated employer.
		{id: "mk-1", source: "mabumbe", title: "Mechanical Operator", issuer: "Mikano International", country: "NG", location: "Nigeria", firstSeen: day(2)},
		{id: "mk-2", source: "mabumbe", title: "Mechanical Operator", issuer: "Mikano Internation", country: "NG", location: "Nigeria", firstSeen: day(4)},
		// Two towns' openings stay apart, and a country-only copy of them
		// cannot tell which it is.
		{id: "g4-1", source: "boarda", title: "Security Guard", issuer: "G4S Kenya", country: "KE", city: "Nairobi", location: "Nairobi", firstSeen: day(1)},
		{id: "g4-2", source: "boarda", title: "Security Guard", issuer: "G4S Kenya", country: "KE", city: "Mombasa", location: "Mombasa", firstSeen: day(2)},
		{id: "g4-3", source: "boardb", title: "Security Guard", issuer: "G4S Kenya", country: "KE", location: "Kenya", firstSeen: day(3)},
		// Another country is another opening.
		{id: "dr-1", source: "boarda", title: "Driver", issuer: "Coinbox", country: "NG", location: "Nigeria", firstSeen: day(1)},
		{id: "dr-2", source: "boarda", title: "Driver", issuer: "Coinbox", country: "GH", location: "Ghana", firstSeen: day(2)},
		// A hidden listing is not merged into, nor merged.
		{id: "hd-1", source: "boarda", title: "Cook", issuer: "Hotel Lux", country: "KE", location: "Kenya", firstSeen: day(1), hidden: true},
		{id: "hd-2", source: "boardb", title: "Cook", issuer: "Hotel Lux", country: "KE", location: "Kenya", firstSeen: day(2)},
	})

	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 3, rep.Duplicates, "vf-2, vf-3 and mk-2 are merged")

	visible := func(id string) (bool, string) {
		var r struct {
			Hidden       bool
			HiddenReason sql.NullString
		}
		require.NoError(t, g.Raw(`SELECT hidden, hidden_reason FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
		return !r.Hidden, r.HiddenReason.String
	}
	for _, id := range []string{"vf-1", "mk-1", "g4-1", "g4-2", "g4-3", "dr-1", "dr-2", "hd-2"} {
		ok, reason := visible(id)
		require.True(t, ok, "%s stays live (%s)", id, reason)
	}
	for dup, survivor := range map[string]string{"vf-2": "vf-1", "vf-3": "vf-1", "mk-2": "mk-1"} {
		ok, reason := visible(dup)
		require.False(t, ok, dup)
		require.Equal(t, "duplicate of "+survivor, reason)

		var owner string
		require.NoError(t, g.Raw(`SELECT canonical_id FROM opportunity_identities WHERE hard_key = ?`, "hk-"+dup).Scan(&owner).Error)
		require.Equal(t, survivor, owner, "the duplicate's posting now resolves to the survivor")
		var lineage int64
		require.NoError(t, g.Raw(`SELECT count(*) FROM opportunity_sources WHERE canonical_id = ? AND external_id = ?`, survivor, "ext-"+dup).Scan(&lineage).Error)
		require.EqualValues(t, 1, lineage, "the duplicate's board lineage keeps the survivor live")

		var audit catalogfix.RepairRecord
		require.NoError(t, g.Where("fixture = ? AND canonical_id = ?", "duplicate-listings/v1", dup).First(&audit).Error)
		require.Equal(t, "merge", audit.Action)
		require.Contains(t, string(audit.After), survivor)
	}
	var keys int64
	require.NoError(t, g.Raw(`SELECT count(*) FROM opportunity_listing_keys`).Scan(&keys).Error)
	require.EqualValues(t, 8, keys, "every live listing has its listing key, so a later posting joins it")

	again, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Zero(t, again.Duplicates, "a re-run changes nothing")
	var audits int64
	require.NoError(t, g.Raw(`SELECT count(*) FROM catalog_repairs WHERE fixture = 'duplicate-listings/v1'`).Scan(&audits).Error)
	require.EqualValues(t, 3, audits)
}
