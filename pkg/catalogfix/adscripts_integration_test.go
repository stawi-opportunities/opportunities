//go:build integration

package catalogfix_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/pkg/publish"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

const adPush = `(adsbygoogle = window.adsbygoogle || []).push({});`
const adClient = `(adsbygoogle = window.adsbygoogle || []).push({ google_ad_client: &#34;ca-pub-0246961137609187&#34;, enable_page_level_ads: true });`

type adRow struct {
	Description, HowToApply, DescriptionRaw, AttrDescription *string
}

func readAdRow(t *testing.T, g *gorm.DB, id string) adRow {
	t.Helper()
	var r adRow
	require.NoError(t, g.Raw(`SELECT description, how_to_apply, description_raw, attributes->>'description' AS attr_description
		FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
	return r
}

func TestStripAdScripts_CleansStoredRowsOnceAndAudits(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	g = g.WithContext(ctx)

	cook := `<p>` + adPush + ` ` + adClient + `Cook needed in Nairobi. ` + adPush + `Apply by email.</p>`
	require.NoError(t, g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, how_to_apply, description_raw, apply_url, attributes, hidden, status)
		VALUES
		('ads1', 's-ads1', 'job', 'Cook', ?, ?, NULL, 'https://x.test/1', jsonb_build_object('description', ?::text, 'content_hash', 'h1'), false, 'active'),
		('ads2', 's-ads2', 'job', 'Driver', 'Held back', NULL, ?, 'https://x.test/2', '{}'::jsonb, false, 'active'),
		('ads3', 's-ads3', 'job', 'Guard', ?, NULL, NULL, 'https://x.test/3', '{}'::jsonb, true, 'closed'),
		('clean', 's-clean', 'job', 'AdSense specialist', '<p>Manage AdSense and adsbygoogle placements.</p>', NULL, NULL, 'https://x.test/4', '{}'::jsonb, false, 'active')`,
		cook, `<p>Email us. `+adPush+`</p>`, cook,
		`<p>Drive. `+adPush+`</p>`,
		`<p>`+adPush+`Guard.</p>`).Error)
	var before struct{ UpdatedAt string }
	require.NoError(t, g.Raw(`SELECT updated_at::text FROM opportunities WHERE canonical_id = 'clean'`).Scan(&before).Error)

	n, err := catalogfix.StripAdScripts(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 3, n, "every row holding an ad script is cleaned, live or not")

	r := readAdRow(t, g, "ads1")
	require.Equal(t, `<p>Cook needed in Nairobi. Apply by email.</p>`, *r.Description)
	require.Equal(t, `<p>Email us.</p>`, *r.HowToApply)
	require.Equal(t, `<p>Cook needed in Nairobi. Apply by email.</p>`, *r.AttrDescription)
	r = readAdRow(t, g, "ads2")
	require.Equal(t, `<p>Drive.</p>`, *r.DescriptionRaw, "the held text awaiting the peel is cleaned too")
	require.Equal(t, "Held back", *r.Description)
	require.Nil(t, r.AttrDescription, "attributes without a description are left alone")
	require.Equal(t, `<p>Guard.</p>`, *readAdRow(t, g, "ads3").Description)

	clean := readAdRow(t, g, "clean")
	require.Equal(t, `<p>Manage AdSense and adsbygoogle placements.</p>`, *clean.Description)
	var after struct{ UpdatedAt string }
	require.NoError(t, g.Raw(`SELECT updated_at::text FROM opportunities WHERE canonical_id = 'clean'`).Scan(&after).Error)
	require.Equal(t, before.UpdatedAt, after.UpdatedAt, "a row without an ad script is not touched")

	var audit []catalogfix.RepairRecord
	require.NoError(t, g.Where("fixture = ?", catalogfix.AdScriptsFixture).Order("canonical_id").Find(&audit).Error)
	require.Len(t, audit, 3)
	require.Equal(t, "ads1", audit[0].CanonicalID)
	require.Equal(t, "strip_ad_scripts", audit[0].Action)
	require.Contains(t, string(audit[0].Before), "google_ad_client", "the audit row names what was removed")
	require.Contains(t, string(audit[0].Before), `"description"`)
	require.Contains(t, string(audit[0].After), `"description"`)

	n, err = catalogfix.StripAdScripts(ctx, g)
	require.NoError(t, err)
	require.Zero(t, n, "a re-run changes nothing")
	var count int64
	require.NoError(t, g.Model(&catalogfix.RepairRecord{}).Where("fixture = ?", catalogfix.AdScriptsFixture).Count(&count).Error)
	require.EqualValues(t, 3, count)
}

// A row rewritten after the cleanup read it keeps the newer text, and its
// claim rolls back so the next run looks at it again.
func TestStripAdScripts_RowChangedSinceReadIsLeftForTheNextRun(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	g = g.WithContext(ctx)
	require.NoError(t, g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, apply_url)
		VALUES ('ads1', 's-ads1', 'job', 'Cook', ?, 'https://x.test/1')`, `<p>`+adPush+`Cook.</p>`).Error)

	// A crawl rewrites the description while the fixture works on its read.
	g.Callback().Update().Before("gorm:update").Register("test:concurrent_crawl", func(tx *gorm.DB) {
		if tx.Statement.Table == "opportunities" {
			require.NoError(t, g.Session(&gorm.Session{NewDB: true, SkipHooks: true}).
				Exec(`UPDATE opportunities SET description = ? WHERE canonical_id = 'ads1'`, `<p>`+adPush+`Cook, edited.</p>`).Error)
		}
	})
	n, err := catalogfix.StripAdScripts(ctx, g)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, `<p>`+adPush+`Cook, edited.</p>`, *readAdRow(t, g, "ads1").Description)
	var count int64
	require.NoError(t, g.Model(&catalogfix.RepairRecord{}).Count(&count).Error)
	require.Zero(t, count, "the claim rolled back with the change")

	require.NoError(t, g.Callback().Update().Remove("test:concurrent_crawl"))
	n, err = catalogfix.StripAdScripts(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, `<p>Cook, edited.</p>`, *readAdRow(t, g, "ads1").Description)
}

func TestStripAdScripts_ColumnCases(t *testing.T) {
	tests := []struct {
		name         string
		desc, raw    *string
		attrs        string
		attrIsObject bool
		wantChanged  int
		want         adRow
	}{
		{
			name: "only the held raw text changes", desc: strp("Held back"), raw: strp(`<p>Drive. ` + adPush + `</p>`), attrs: `{}`,
			wantChanged: 1, want: adRow{Description: strp("Held back"), DescriptionRaw: strp(`<p>Drive.</p>`)},
		},
		{
			name: "only the attributes copy changes", desc: strp("<p>Drive.</p>"), attrs: `{"description": "<p>Drive. ` + `(adsbygoogle = window.adsbygoogle || []).push({});` + `</p>"}`,
			wantChanged: 1, want: adRow{Description: strp("<p>Drive.</p>"), AttrDescription: strp("<p>Drive.</p>")},
		},
		{
			name: "a description that is only script is cleared", desc: strp(`<p>` + adPush + `</p>`), attrs: `{}`,
			wantChanged: 1, want: adRow{},
		},
		{
			name: "held raw text that is only script stays for the peel", desc: strp("Held back"), raw: strp(`<p>` + adPush + `</p>`), attrs: `{}`,
			wantChanged: 0, want: adRow{Description: strp("Held back"), DescriptionRaw: strp(`<p>` + adPush + `</p>`)},
		},
		{
			name: "a non-string attributes description is left alone", desc: strp("<p>Drive.</p>"), attrs: `{"description": {"text": "(adsbygoogle = window.adsbygoogle || []).push({});"}}`,
			attrIsObject: true, wantChanged: 0, want: adRow{Description: strp("<p>Drive.</p>")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
			require.NoError(t, err)
			g = g.WithContext(ctx)
			require.NoError(t, g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, description_raw, apply_url, attributes)
				VALUES ('r1', 's-r1', 'job', 'Driver', ?, ?, 'https://x.test/1', ?::jsonb)`, tc.desc, tc.raw, tc.attrs).Error)

			n, err := catalogfix.StripAdScripts(ctx, g)
			require.NoError(t, err)
			require.Equal(t, tc.wantChanged, n)
			got := readAdRow(t, g, "r1")
			if tc.attrIsObject {
				require.Contains(t, *got.AttrDescription, "adsbygoogle", "the object is not rewritten")
				got.AttrDescription = nil
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func strp(s string) *string { return &s }

// The cleanup stores the sanitiser's output: removing a fragment can never
// leave live markup in a row.
func TestStripAdScripts_StoresSanitisedOutput(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	g = g.WithContext(ctx)
	hostile := `<p>&lt;scr` + adPush + `ipt&gt;alert(1)&lt;/script&gt; <scr` + adPush + `ipt>alert(2)</script></p>`
	require.NoError(t, g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, apply_url)
		VALUES ('h1', 's-h1', 'job', 'Cook', ?, 'https://x.test/1')`, hostile).Error)

	n, err := catalogfix.StripAdScripts(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got := *readAdRow(t, g, "h1").Description
	require.NotContains(t, got, "<script")
	require.NotContains(t, got, "adsbygoogle")
	require.Equal(t, got, publish.SanitizeHTML(got))
}
