//go:build integration

package catalogfix_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type placeRow struct {
	id, country, region, city string
	attrs                     map[string]any
}

type storedPlace struct {
	Region       sql.NullString
	AttrRegion   any
	HasAttr      bool
	LocationText any
	Identity     string
}

func seedPlaces(t *testing.T, ctx context.Context, db *sql.DB, rows []placeRow) {
	t.Helper()
	for _, r := range rows {
		if r.attrs == nil {
			r.attrs = map[string]any{}
		}
		raw, err := json.Marshal(r.attrs)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, country, region, city, apply_url, attributes)
			VALUES ($1::text, 'slug-'||$1::text, 'job', 'Guard', NULLIF($2,''), NULLIF($3,''), NULLIF($4,''),
			 'https://x.test/'||$1::text, $5::jsonb)`,
			r.id, r.country, r.region, r.city, string(raw))
		require.NoError(t, err)
		// The posting's identity is never touched by a display repair.
		_, err = db.ExecContext(ctx, `INSERT INTO opportunity_identities (hard_key, canonical_id) VALUES ($1, $2)`, "hk-"+r.id, r.id)
		require.NoError(t, err)
	}
}

func loadPlace(t *testing.T, ctx context.Context, db *sql.DB, id string) storedPlace {
	t.Helper()
	var (
		p   storedPlace
		raw []byte
	)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT o.region, o.attributes, i.hard_key FROM opportunities o
		JOIN opportunity_identities i ON i.canonical_id = o.canonical_id WHERE o.canonical_id = $1`, id).
		Scan(&p.Region, &raw, &p.Identity))
	var attrs map[string]any
	require.NoError(t, json.Unmarshal(raw, &attrs))
	p.AttrRegion, p.HasAttr = attrs["region"]
	p.LocationText = attrs["location_text"]
	return p
}

func TestFixRegions_NamesCodesDropsBucketsOnceAndAudited(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	seedPlaces(t, ctx, db, []placeRow{
		{id: "bucket", country: "MW", region: "southern_africa",
			attrs: map[string]any{"region": "southern_africa", "location_text": "southern_africa, MW"}},
		{id: "west", country: "NG", region: "west_africa", attrs: map[string]any{"region": "west_africa"}},
		{id: "code", country: "MW", region: "09", city: "Lilongwe",
			attrs: map[string]any{"region": "09", "city": "Lilongwe", "location_text": "Lilongwe"}},
		{id: "iso", country: "ZA", region: "GP", city: "Johannesburg", attrs: map[string]any{"region": "GP"}},
		{id: "unknown", country: "NG", region: "PL", city: "Jos"},
		{id: "synth", country: "ZA", region: "GP", city: "Johannesburg",
			attrs: map[string]any{"location_text": "Johannesburg, southern_africa, ZA"}},
		// Clean rows: a name, a board's own text, nothing at all.
		{id: "name", country: "KE", region: "Kiambu", city: "Thika", attrs: map[string]any{"region": "Kiambu", "location_text": "Thika, Kenya"}},
		{id: "board", country: "ZA", attrs: map[string]any{"location_text": "Southern Africa"}},
		{id: "none", country: "KE"},
		// Short real names are names, not codes.
		{id: "oyo", country: "NG", region: "Oyo", city: "Ibadan", attrs: map[string]any{"region": "Oyo"}},
		{id: "imo", country: "NG", region: "Imo"},
	})

	n, err := catalogfix.FixRegions(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 6, n)

	cases := []struct {
		id         string
		wantRegion string // "" = NULL
		wantAttr   any    // nil = absent
		wantLoc    any
	}{
		{"bucket", "", nil, "MW"},
		{"west", "", nil, nil},
		{"code", "Central Region", "Central Region", "Lilongwe"},
		{"iso", "Gauteng", "Gauteng", nil},
		{"unknown", "", nil, nil},
		{"synth", "Gauteng", nil, "Johannesburg, ZA"},
		{"name", "Kiambu", "Kiambu", "Thika, Kenya"},
		{"board", "", nil, "Southern Africa"},
		{"none", "", nil, nil},
		{"oyo", "Oyo", "Oyo", nil},
		{"imo", "Imo", nil, nil},
	}
	for _, c := range cases {
		p := loadPlace(t, ctx, db, c.id)
		require.Equal(t, c.wantRegion, p.Region.String, c.id)
		require.Equal(t, c.wantRegion != "", p.Region.Valid, "%s: region NULL when nothing to show", c.id)
		require.Equal(t, c.wantAttr != nil, p.HasAttr, c.id)
		if c.wantAttr != nil {
			require.Equal(t, c.wantAttr, p.AttrRegion, c.id)
		}
		require.Equal(t, c.wantLoc, p.LocationText, c.id)
		require.Equal(t, "hk-"+c.id, p.Identity, "%s: identity untouched", c.id)
	}

	var audits []catalogfix.RepairRecord
	require.NoError(t, g.Where("fixture = ?", "region-names/v1").Order("canonical_id").Find(&audits).Error)
	require.Len(t, audits, 6)
	require.Equal(t, "bucket", audits[0].CanonicalID)
	require.JSONEq(t, `{"region":"southern_africa","attr_region":"southern_africa","location_text":"southern_africa, MW"}`, string(audits[0].Before))
	require.JSONEq(t, `{"region":null,"attr_region":null,"location_text":"MW"}`, string(audits[0].After))

	// A re-run changes nothing.
	n, err = catalogfix.FixRegions(ctx, g)
	require.NoError(t, err)
	require.Zero(t, n)
	var count int64
	require.NoError(t, g.Model(&catalogfix.RepairRecord{}).Where("fixture = ?", "region-names/v1").Count(&count).Error)
	require.EqualValues(t, 6, count)

	// Run applies it as part of the catalog fixture.
	seedPlaces(t, ctx, db, []placeRow{{id: "later", country: "UG", region: "C", city: "Kampala"}})
	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 1, rep.Regions)
	require.Equal(t, "Central Region", loadPlace(t, ctx, db, "later").Region.String)
}
