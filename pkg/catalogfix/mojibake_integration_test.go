//go:build integration

package catalogfix_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestRun_RepairsDoubleEncodedText(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	insert := func(id, title, desc, issuer string, attrs map[string]any) {
		t.Helper()
		if attrs == nil {
			attrs = map[string]any{}
		}
		attrs["categories"] = []string{"other"}
		raw, err := json.Marshal(attrs)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, description, issuing_entity, apply_url, attributes)
			VALUES ($1::text, 'slug-'||$1::text, 'job', $2, $3, $4, 'https://remoteok.com/remote-jobs/'||$1::text, $5::jsonb)`,
			id, title, desc, issuer, string(raw))
		require.NoError(t, err)
	}
	// The audit's RemoteOK listing, as stored.
	brokenDesc := "SGS â\u0080\u0093 the worldâ\u0080\u0099s leading testing,Â inspectionÂ and certification company."
	insert("sgs", "Social Systems Lead Auditor â\u0080\u0093 North UK", brokenDesc, "SGS",
		map[string]any{"description": brokenDesc, "location_text": "SÃ£o Paulo", "skills": []any{"Auditâ€™s", "ISO"}})
	// Correct text with the same letters: untouched.
	insert("ok", "Chef de Partie – Café São Paulo", "Ça va: pâte, naïve, Âge.", "Société Générale", nil)
	insert("plain", "Accountant", "Plain text.", "Acme", nil)

	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 1, rep.Mojibake)

	type row struct {
		Title, Description, IssuingEntity string
		Attributes                        []byte
	}
	load := func(id string) (row, map[string]any) {
		t.Helper()
		var r row
		require.NoError(t, g.Raw(`SELECT title, description, issuing_entity, attributes FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
		var attrs map[string]any
		require.NoError(t, json.Unmarshal(r.Attributes, &attrs))
		return r, attrs
	}
	sgs, attrs := load("sgs")
	fixedDesc := "SGS – the world’s leading testing, inspection and certification company."
	require.Equal(t, "Social Systems Lead Auditor – North UK", sgs.Title)
	require.Equal(t, fixedDesc, sgs.Description)
	require.Equal(t, fixedDesc, attrs["description"])
	require.Equal(t, "São Paulo", attrs["location_text"])
	require.Equal(t, []any{"Audit’s", "ISO"}, attrs["skills"])
	require.Equal(t, []any{"other"}, attrs["categories"], "other attributes are kept")
	ok, _ := load("ok")
	require.Equal(t, "Chef de Partie – Café São Paulo", ok.Title)
	require.Equal(t, "Ça va: pâte, naïve, Âge.", ok.Description)

	// The repair is in the log with the fields before and after.
	var logged []catalogfix.RepairRecord
	require.NoError(t, g.Where("fixture = ?", catalogfix.MojibakeFixture).Find(&logged).Error)
	require.Len(t, logged, 1)
	require.Equal(t, "sgs", logged[0].CanonicalID)
	var before, after map[string]any
	require.NoError(t, json.Unmarshal(logged[0].Before, &before))
	require.NoError(t, json.Unmarshal(logged[0].After, &after))
	require.Equal(t, brokenDesc, before["description"])
	require.Equal(t, fixedDesc, after["description"])
	require.NotContains(t, after, "issuing_entity", "only changed fields are logged")

	// Idempotent: a second run changes nothing.
	rep, err = catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Zero(t, rep.Mojibake)
}
