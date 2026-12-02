//go:build integration

package catalogfix_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type row struct {
	id, source, kind, title, issuer, country, region string
	deadline, posted                                 *time.Time
	attrs                                            map[string]any
}

type stored struct {
	Title, Issuer, Country, Region, LocationText string
	Deadline                                     *time.Time
	Attrs                                        map[string]any
}

func seed(t *testing.T, ctx context.Context, db *sql.DB, lastSeen time.Time, rows []row) {
	t.Helper()
	for _, r := range rows {
		if r.attrs == nil {
			r.attrs = map[string]any{}
		}
		raw, err := json.Marshal(r.attrs)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, source_id, title, issuing_entity, country, region, apply_url,
			 deadline, last_seen_at, first_seen_at, posted_at, attributes)
			VALUES ($1::text, 'slug-'||$1::text, $2, NULLIF($3,''), $4, NULLIF($5,''), NULLIF($6,''), NULLIF($7,''),
			 CASE WHEN $3 = 'bm-ke' THEN 'https://www.brightermonday.co.ke/listings/'||$1::text ELSE 'https://x.test/'||$1::text END, $8, $9::timestamptz, $9::timestamptz, COALESCE($11::timestamptz, $9::timestamptz - interval '10 days'), $10::jsonb)`,
			r.id, r.kind, r.source, r.title, r.issuer, r.country, r.region, r.deadline, lastSeen, string(raw), r.posted)
		require.NoError(t, err)
	}
}

func load(t *testing.T, ctx context.Context, db *sql.DB, id string) stored {
	t.Helper()
	var (
		s                       stored
		issuer, country, region sql.NullString
		deadline                sql.NullTime
		raw                     []byte
	)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT title, issuing_entity, country, region, deadline, attributes
		FROM opportunities WHERE canonical_id = $1`, id).Scan(&s.Title, &issuer, &country, &region, &deadline, &raw))
	s.Issuer, s.Country, s.Region = issuer.String, country.String, region.String
	if deadline.Valid {
		d := deadline.Time.UTC()
		s.Deadline = &d
	}
	require.NoError(t, json.Unmarshal(raw, &s.Attrs))
	s.LocationText, _ = s.Attrs["location_text"].(string)
	return s
}

func TestRun_RepairsExistingCatalogRows(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	lastSeen := time.Date(2026, 11, 29, 13, 34, 0, 0, time.UTC)
	synthetic := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	real := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	seed(t, ctx, db, lastSeen, []row{
		// BrighterMonday "Unspecified": Andorra, crawl day + 30, shouted title.
		{id: "bm-1", source: "bm-ke", kind: "job", title: "IT OFFICER – SOFTWARE DEVELOPMENT &amp; DIGITAL TRANSFORMATION",
			issuer: "Esquire &amp; Co", country: "AD", region: "Andorra", deadline: &synthetic,
			attrs: map[string]any{"deadline": "2026-12-29T00:00:00Z", "country": "AD", "region": "Andorra",
				"location_text": "Andorra, AD", "title": "IT OFFICER – SOFTWARE DEVELOPMENT &amp; DIGITAL TRANSFORMATION"}},
		// Siblings of the same source tell us its country.
		{id: "bm-2", source: "bm-ke", kind: "job", title: "Sales Executive", issuer: "Acme", country: "KE", region: "Kenya", deadline: &real,
			attrs: map[string]any{"deadline": "2026-12-15T00:00:00Z"}},
		{id: "bm-3", source: "bm-ke", kind: "job", title: "Data Analyst", issuer: "Acme", country: "KE", region: "Kenya"},
		{id: "bm-4", source: "bm-ke", kind: "job", title: "Boiler Operator", issuer: "Acme", country: "UG"},
		// Posted on the last crawl day: posted + 30 may be the employer's.
		// Another board's identical date is its own: the rule is per board.
		{id: "otherboard", source: "other", kind: "job", title: "Cook", issuer: "Hotel", country: "KE", deadline: &synthetic},
		{id: "fresh", source: "bm-ke", kind: "job", title: "Driver", issuer: "Fleet", country: "NG", deadline: &synthetic, posted: &lastSeen},
		// Re-crawled before the fixture: real country, placeholder region left.
		{id: "stale", source: "bm-ke", kind: "job", title: "Cashier", issuer: "Shop", country: "KE", region: "Andorra",
			attrs: map[string]any{"region": "Andorra"}},
		// An Andorra row of a source with no other country is left unknown.
		{id: "lone", source: "lone-src", kind: "job", title: "Teacher", issuer: "School", country: "AD", region: "Andorra"},
		// A genuine Andorran listing names its town: kept.
		{id: "andorra", source: "bm-ke", kind: "job", title: "Ski Instructor", issuer: "Resort", country: "AD", region: "Andorra",
			attrs: map[string]any{"city": "Andorra la Vella"}},
		// Already clean, categorised, and a non-job: untouched.
		{id: "ok", source: "other", kind: "job", title: "Senior QA Engineer (AWS)", issuer: "Beta", country: "NG",
			attrs: map[string]any{"categories": []string{"Programming"}}},
		// Labels stored verbatim by older ingest are mapped into the taxonomy.
		{id: "legacy-label", source: "other", kind: "job", title: "Agent", issuer: "Acme", country: "KE",
			attrs: map[string]any{"categories": []string{"Customer Support", "customer-support"}}},
		{id: "legacy-board", source: "other", kind: "job", title: "Senior Accountant", issuer: "Acme", country: "KE",
			attrs: map[string]any{"categories": []string{"IT & Telecoms"}}},
		// Every kind gets a category from its own taxonomy.
		{id: "sch", source: "other", kind: "scholarship", title: "MASTERS SCHOLARSHIP", country: "NG",
			attrs: map[string]any{"field_of_study": "Mechanical Engineering"}},
		{id: "tdr", source: "other", kind: "tender", title: "SUPPLY OF ICT EQUIPMENT", country: "KE"},
	})

	_, err = db.ExecContext(ctx, `UPDATE opportunities SET city = 'Andorra la Vella' WHERE canonical_id = 'andorra'`)
	require.NoError(t, err)

	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, "AD", load(t, ctx, db, "andorra").Country, "a genuine Andorran listing keeps its country")

	bm1 := load(t, ctx, db, "bm-1")
	require.Equal(t, "IT Officer – Software Development & Digital Transformation", bm1.Title)
	require.Equal(t, bm1.Title, bm1.Attrs["title"])
	require.Equal(t, "Esquire & Co", bm1.Issuer)
	require.Equal(t, "KE", bm1.Country, "the source's dominant country replaces the placeholder")
	require.Empty(t, bm1.Region)
	require.Equal(t, "KE", bm1.Attrs["country"])
	require.NotContains(t, bm1.Attrs, "region")
	require.Equal(t, "KE", bm1.LocationText)
	require.Nil(t, bm1.Deadline, "crawl day + 30 is the board's default")
	require.NotContains(t, bm1.Attrs, "deadline")
	require.Equal(t, []any{"devops"}, bm1.Attrs["categories"])

	bm2 := load(t, ctx, db, "bm-2")
	require.NotNil(t, bm2.Deadline, "a real deadline stays")
	require.Equal(t, real, *bm2.Deadline)
	require.Equal(t, "2026-12-15T00:00:00Z", bm2.Attrs["deadline"])
	require.Equal(t, []any{"sales"}, bm2.Attrs["categories"])
	require.Equal(t, []any{"data"}, load(t, ctx, db, "bm-3").Attrs["categories"])

	fresh := load(t, ctx, db, "fresh")
	require.NotNil(t, fresh.Deadline, "posted on the crawl day: kept until a later crawl shows it moving")
	stale := load(t, ctx, db, "stale")
	require.Equal(t, "KE", stale.Country)
	require.Empty(t, stale.Region)
	require.NotContains(t, stale.Attrs, "region")
	require.NotContains(t, load(t, ctx, db, "bm-4").Attrs, "categories", "no functional match: no category, not other")

	lone := load(t, ctx, db, "lone")
	require.Equal(t, "AD", lone.Country, "no other country for the source: it may be genuine, kept")
	require.Equal(t, "Andorra", lone.Region)
	require.NotNil(t, load(t, ctx, db, "otherboard").Deadline, "the deadline rule only applies to boards that stamp it")

	ok := load(t, ctx, db, "ok")
	require.Equal(t, "Senior QA Engineer (AWS)", ok.Title)
	require.Equal(t, []any{"programming"}, ok.Attrs["categories"], "stored as the taxonomy slug")
	legacyLabel := load(t, ctx, db, "legacy-label")
	require.Equal(t, []any{"customer-support"}, legacyLabel.Attrs["categories"])
	require.Equal(t, []any{"Customer Support", "customer-support"}, legacyLabel.Attrs["source_categories"],
		"the board's own labels are kept, not lost")
	require.Equal(t, []any{"IT & Telecoms"}, load(t, ctx, db, "legacy-board").Attrs["source_categories"])
	require.NotContains(t, ok.Attrs, "source_categories", "nothing to keep when only the case changed")
	require.Equal(t, []any{"finance"}, load(t, ctx, db, "legacy-board").Attrs["categories"],
		"a label outside the taxonomy is dropped and the title classified")
	sch := load(t, ctx, db, "sch")
	require.Equal(t, "Masters Scholarship", sch.Title)
	require.Equal(t, []any{"stem"}, sch.Attrs["categories"], "a scholarship classifies by its field of study")
	tdr := load(t, ctx, db, "tdr")
	require.Equal(t, "Supply of ICT Equipment", tdr.Title)
	require.Equal(t, []any{"it"}, tdr.Attrs["categories"])
	require.Equal(t, []any{"education"}, load(t, ctx, db, "lone").Attrs["categories"])

	require.Equal(t, 3, rep.Titles)
	require.Equal(t, 2, rep.Locations)
	require.Equal(t, 1, rep.Deadlines)
	require.Equal(t, 3, rep.Relabelled)
	require.Equal(t, []any{"hospitality"}, load(t, ctx, db, "otherboard").Attrs["categories"], "a cook is hospitality work")
	require.Equal(t, 11, rep.Categories)

	// Idempotent: a second run changes nothing.
	again, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, catalogfix.Report{}, again)
}
