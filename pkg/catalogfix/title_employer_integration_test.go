//go:build integration

package catalogfix_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestRun_SplitsTitleAtEmployerOnceAndAudited(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	seen := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	farm := "Farm Poultry Attendant at Regal Bablo Farms"
	seed(t, ctx, db, seen, []row{
		{id: "same", kind: "job", country: "KE", title: farm, issuer: farm},
		{id: "none", kind: "job", country: "KE", title: "Montessori Teacher at Little Angels School"},
		{id: "real", kind: "job", country: "KE", title: "Nurse at Ward 4", issuer: "Kenyatta National Hospital"},
		{id: "phrase", kind: "job", country: "KE", title: "Work at home data entry"},
		{id: "town", kind: "job", country: "KE", title: "Driver at Nairobi"},
	})

	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 2, rep.TitleEmployers)

	s := load(t, ctx, db, "same")
	require.Equal(t, "Farm Poultry Attendant", s.Title)
	require.Equal(t, "Regal Bablo Farms", s.Issuer)
	s = load(t, ctx, db, "none")
	require.Equal(t, "Montessori Teacher", s.Title)
	require.Equal(t, "Little Angels School", s.Issuer)
	s = load(t, ctx, db, "real")
	require.Equal(t, "Nurse at Ward 4", s.Title, "a listing with its own employer is left alone")
	require.Equal(t, "Kenyatta National Hospital", s.Issuer)
	require.Equal(t, "Work at home data entry", load(t, ctx, db, "phrase").Title)
	s = load(t, ctx, db, "town")
	require.Equal(t, "Driver at Nairobi", s.Title, "a town is not an employer")
	require.Empty(t, s.Issuer)

	var slug string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT slug FROM opportunities WHERE canonical_id = 'same'`).Scan(&slug))
	require.Equal(t, "slug-same", slug, "published URLs are kept")

	// The audit trail: one row per change, with the values before and after.
	var before, after []byte
	require.NoError(t, db.QueryRowContext(ctx, `SELECT before, after FROM catalog_repairs
		WHERE fixture = 'title-at-employer/v1' AND canonical_id = 'same'`).Scan(&before, &after))
	var b, a map[string]any
	require.NoError(t, json.Unmarshal(before, &b))
	require.NoError(t, json.Unmarshal(after, &a))
	require.Equal(t, farm, b["title"])
	require.Equal(t, farm, b["issuing_entity"])
	require.Equal(t, "Regal Bablo Farms", a["issuing_entity"])

	// Idempotent: a second setup Job changes nothing and logs nothing new.
	rep, err = catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Zero(t, rep.TitleEmployers)
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM catalog_repairs WHERE fixture = 'title-at-employer/v1'`).Scan(&n))
	require.Equal(t, 2, n)
}
